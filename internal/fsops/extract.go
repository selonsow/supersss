package fsops

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ExtractResult summarizes a completed server-side archive extraction.
type ExtractResult struct {
	Mount       string `json:"mount"`
	Destination string `json:"destination"`
	FilesCount  int    `json:"filesCount"`
	TotalBytes  int64  `json:"totalBytes"`
}

// IsExtractableArchive reports whether SuperSSS natively supports extracting this archive.
func IsExtractableArchive(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".zip") ||
		strings.HasSuffix(low, ".tar.gz") ||
		strings.HasSuffix(low, ".tgz") ||
		strings.HasSuffix(low, ".tar")
}

// ExtractArchive extracts a .zip, .tar.gz, .tgz, or .tar archive safely via local VPS staging,
// enforcing strict zip-slip containment and sequential FUSE commits.
func (s *Service) ExtractArchive(ctx context.Context, mountID, archiveVPath, destDirVPath string) (ExtractResult, error) {
	m, cleanArcV, arcAbs, err := s.Mounts.Resolve(mountID, archiveVPath)
	if err != nil {
		return ExtractResult{}, err
	}
	if !IsExtractableArchive(cleanArcV) {
		return ExtractResult{}, errors.New("unsupported archive format (supported: .zip, .tar.gz, .tgz, .tar)")
	}
	fi, err := os.Stat(arcAbs)
	if err != nil || fi.IsDir() {
		return ExtractResult{}, errors.New("archive file not found")
	}

	if strings.TrimSpace(destDirVPath) == "" {
		// Default destination: sibling folder named after archive stem
		base := archiveStem(path.Base(cleanArcV))
		destDirVPath = CleanVirtualPath(path.Join(path.Dir(cleanArcV), base))
	}
	_, cleanDstV, dstAbs, err := s.Mounts.Resolve(m.ID, destDirVPath)
	if err != nil {
		return ExtractResult{}, err
	}

	// Stage archive locally first (avoids random seek/reads over Google Drive FUSE for zip central directory)
	stageDir, err := os.MkdirTemp(s.TempDir, "extract-*")
	if err != nil {
		if mkErr := os.MkdirAll(s.TempDir, 0o755); mkErr != nil {
			return ExtractResult{}, mkErr
		}
		stageDir, err = os.MkdirTemp(s.TempDir, "extract-*")
		if err != nil {
			return ExtractResult{}, err
		}
	}
	defer os.RemoveAll(stageDir)

	localArchive := filepath.Join(stageDir, path.Base(cleanArcV))
	s.publishExtractProgress(m.ID, cleanArcV, cleanDstV, "staging", 0, 0)
	if err := CopyFileSequential(arcAbs, localArchive, nil); err != nil {
		return ExtractResult{}, fmt.Errorf("stage archive: %w", err)
	}

	stageOut := filepath.Join(stageDir, "out")
	if err := os.MkdirAll(stageOut, 0o755); err != nil {
		return ExtractResult{}, err
	}

	s.publishExtractProgress(m.ID, cleanArcV, cleanDstV, "extracting", 0, 0)
	low := strings.ToLower(cleanArcV)
	var filesCount int
	var totalBytes int64
	if strings.HasSuffix(low, ".zip") {
		filesCount, totalBytes, err = extractZipLocal(ctx, localArchive, stageOut)
	} else {
		filesCount, totalBytes, err = extractTarLocal(ctx, localArchive, stageOut, strings.HasSuffix(low, ".gz") || strings.HasSuffix(low, ".tgz"))
	}
	if err != nil {
		return ExtractResult{}, err
	}

	if err := os.MkdirAll(dstAbs, 0o755); err != nil {
		return ExtractResult{}, err
	}

	// Sequentially commit staged files to mount root
	committed := 0
	err = filepath.WalkDir(stageOut, func(cur string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, rerr := filepath.Rel(stageOut, cur)
		if rerr != nil || rel == "." {
			return rerr
		}
		target := filepath.Join(dstAbs, rel)
		if !isWithin(dstAbs, target) {
			return ErrPathEscape
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := CopyFileSequential(cur, target, nil); err != nil {
			return err
		}
		committed++
		if committed == filesCount || committed%5 == 0 {
			s.publishExtractProgress(m.ID, cleanArcV, cleanDstV, "committing", committed, filesCount)
		}
		return nil
	})
	if err != nil {
		return ExtractResult{}, err
	}

	s.Cache.Invalidate(m.ID, path.Dir(cleanDstV))
	s.Cache.Invalidate(m.ID, cleanDstV)
	s.publishExtractProgress(m.ID, cleanArcV, cleanDstV, "done", filesCount, filesCount)
	s.publishFSChanged(m.ID, path.Dir(cleanDstV))

	return ExtractResult{
		Mount:       m.ID,
		Destination: cleanDstV,
		FilesCount:  filesCount,
		TotalBytes:  totalBytes,
	}, nil
}

func (s *Service) publishExtractProgress(mountID, archive, dst, state string, done, total int) {
	if s.Hub != nil {
		s.Hub.Publish("extract.progress", map[string]any{
			"mount":       mountID,
			"archive":     archive,
			"destination": dst,
			"state":       state,
			"done":        done,
			"total":       total,
		})
	}
}

func safeArchiveJoin(baseDir, entryName string) (string, error) {
	norm := strings.ReplaceAll(entryName, "\\", "/")
	if strings.HasPrefix(norm, "/") || (len(norm) >= 2 && norm[1] == ':') {
		return "", fmt.Errorf("zip-slip blocked: %s", entryName)
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("zip-slip blocked: %s", entryName)
		}
	}
	clean := path.Clean(norm)
	if clean == "" || clean == "." {
		return "", nil
	}
	target := filepath.Join(baseDir, filepath.FromSlash(clean))
	if !isWithin(baseDir, target) {
		return "", fmt.Errorf("zip-slip blocked: %s", entryName)
	}
	return target, nil
}

func extractZipLocal(ctx context.Context, zipPath, outDir string) (int, int64, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, 0, fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	const maxFiles = 20000
	var count int
	var totalBytes int64
	buf := make([]byte, 256*1024)

	for _, f := range zr.File {
		if ctx.Err() != nil {
			return count, totalBytes, ctx.Err()
		}
		// Skip symlinks inside archives for security
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		target, err := safeArchiveJoin(outDir, f.Name)
		if err != nil {
			return count, totalBytes, err
		}
		if target == "" {
			continue
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return count, totalBytes, err
			}
			continue
		}
		count++
		if count > maxFiles {
			return count, totalBytes, errors.New("archive exceeds maximum file count limit (20000)")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return count, totalBytes, err
		}
		rc, err := f.Open()
		if err != nil {
			return count, totalBytes, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = rc.Close()
			return count, totalBytes, err
		}
		n, cerr := io.CopyBuffer(out, rc, buf)
		_ = rc.Close()
		if closeErr := out.Close(); cerr == nil {
			cerr = closeErr
		}
		if cerr != nil {
			return count, totalBytes, cerr
		}
		totalBytes += n
	}
	return count, totalBytes, nil
}

func extractTarLocal(ctx context.Context, tarPath, outDir string, gz bool) (int, int64, error) {
	f, err := os.Open(tarPath)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()

	var r io.Reader = f
	if gz {
		gr, err := gzip.NewReader(f)
		if err != nil {
			return 0, 0, fmt.Errorf("open gzip: %w", err)
		}
		defer gr.Close()
		r = gr
	}

	tr := tar.NewReader(r)
	const maxFiles = 20000
	var count int
	var totalBytes int64
	buf := make([]byte, 256*1024)

	for {
		if ctx.Err() != nil {
			return count, totalBytes, ctx.Err()
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, totalBytes, err
		}
		target, err := safeArchiveJoin(outDir, hdr.Name)
		if err != nil {
			return count, totalBytes, err
		}
		if target == "" {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return count, totalBytes, err
			}
		case tar.TypeReg:
			count++
			if count > maxFiles {
				return count, totalBytes, errors.New("archive exceeds maximum file count limit (20000)")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return count, totalBytes, err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return count, totalBytes, err
			}
			n, cerr := io.CopyBuffer(out, tr, buf)
			if closeErr := out.Close(); cerr == nil {
				cerr = closeErr
			}
			if cerr != nil {
				return count, totalBytes, cerr
			}
			totalBytes += n
		default:
			// Ignore symlinks, hardlinks, device nodes for security.
		}
	}
	return count, totalBytes, nil
}

func archiveStem(name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.HasSuffix(low, ".tar.gz"):
		return name[:len(name)-7]
	case strings.HasSuffix(low, ".tgz"):
		return name[:len(name)-4]
	case strings.HasSuffix(low, ".zip"):
		return name[:len(name)-4]
	case strings.HasSuffix(low, ".tar"):
		return name[:len(name)-4]
	default:
		return name + "_extracted"
	}
}
