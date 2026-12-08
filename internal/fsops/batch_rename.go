package fsops

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// BatchRenameRequest defines rules for renaming multiple files at once.
type BatchRenameRequest struct {
	Mount     string   `json:"mount"`
	Paths     []string `json:"paths"`
	Find      string   `json:"find"`
	Replace   string   `json:"replace"`
	UseRegex  bool     `json:"useRegex"`
	Prefix    string   `json:"prefix"`
	Suffix    string   `json:"suffix"`
	Numbering bool     `json:"numbering"`
	StartAt   int      `json:"startAt"`
	PadDigits int      `json:"padDigits"`
	KeepExt   bool     `json:"keepExt"`
	DryRun    bool     `json:"dryRun"`
}

// BatchRenameItem describes one planned or applied rename.
type BatchRenameItem struct {
	OldPath  string `json:"oldPath"`
	NewPath  string `json:"newPath"`
	OldName  string `json:"oldName"`
	NewName  string `json:"newName"`
	Changed  bool   `json:"changed"`
	Conflict bool   `json:"conflict,omitempty"`
	Error    string `json:"error,omitempty"`
}

// BatchRenameResult returns the preview or applied batch rename plan.
type BatchRenameResult struct {
	Items        []BatchRenameItem `json:"items"`
	HasConflicts bool              `json:"hasConflicts"`
	Applied      bool              `json:"applied"`
}

// BatchRename previews or executes a multi-file rename with conflict checks and two-phase swap safety.
func (s *Service) BatchRename(req BatchRenameRequest) (BatchRenameResult, error) {
	if len(req.Paths) == 0 {
		return BatchRenameResult{}, errors.New("no paths provided")
	}
	m, err := s.Mounts.Get(req.Mount)
	if err != nil {
		return BatchRenameResult{}, err
	}

	var re *regexp.Regexp
	if req.UseRegex && req.Find != "" {
		re, err = regexp.Compile(req.Find)
		if err != nil {
			return BatchRenameResult{}, fmt.Errorf("invalid regex: %w", err)
		}
	}
	if req.PadDigits < 1 {
		req.PadDigits = 2
	}
	if req.PadDigits > 8 {
		req.PadDigits = 8
	}

	type resolvedOp struct {
		item   BatchRenameItem
		srcAbs string
		dstAbs string
		parent string
	}

	sourceSet := make(map[string]bool, len(req.Paths))
	ops := make([]resolvedOp, 0, len(req.Paths))

	for i, rawPath := range req.Paths {
		_, cleanV, srcAbs, rerr := s.Mounts.Resolve(m.ID, rawPath)
		if rerr != nil {
			return BatchRenameResult{}, rerr
		}
		if cleanV == "/" {
			return BatchRenameResult{}, ErrForbiddenTarget
		}
		info, serr := os.Stat(srcAbs)
		if serr != nil {
			return BatchRenameResult{}, serr
		}

		oldName := path.Base(cleanV)
		parentV := path.Dir(cleanV)
		sourceSet[cleanV] = true

		stem := oldName
		ext := ""
		if !info.IsDir() && req.KeepExt {
			ext = filepath.Ext(oldName)
			stem = strings.TrimSuffix(oldName, ext)
		}

		newStem := stem
		if req.Find != "" {
			if re != nil {
				newStem = re.ReplaceAllString(newStem, req.Replace)
			} else {
				newStem = strings.ReplaceAll(newStem, req.Find, req.Replace)
			}
		}
		if req.Prefix != "" {
			newStem = req.Prefix + newStem
		}
		if req.Suffix != "" {
			newStem = newStem + req.Suffix
		}
		if req.Numbering {
			num := req.StartAt + i
			fmtStr := fmt.Sprintf("%%0%dd", req.PadDigits)
			if newStem == "" {
				newStem = fmt.Sprintf(fmtStr, num)
			} else {
				newStem = fmt.Sprintf("%s_%s", newStem, fmt.Sprintf(fmtStr, num))
			}
		}
		newName := newStem + ext

		item := BatchRenameItem{
			OldPath: cleanV,
			OldName: oldName,
			NewName: newName,
			Changed: newName != oldName,
		}

		if _, verr := ValidateEntryName(newName); verr != nil {
			item.Conflict = true
			item.Error = verr.Error()
			ops = append(ops, resolvedOp{item: item, srcAbs: srcAbs, parent: parentV})
			continue
		}

		newV := CleanVirtualPath(path.Join(parentV, newName))
		_, _, dstAbs, derr := s.Mounts.Resolve(m.ID, newV)
		if derr != nil {
			item.Conflict = true
			item.Error = derr.Error()
			ops = append(ops, resolvedOp{item: item, srcAbs: srcAbs, parent: parentV})
			continue
		}
		item.NewPath = newV
		ops = append(ops, resolvedOp{item: item, srcAbs: srcAbs, dstAbs: dstAbs, parent: parentV})
	}

	// Detect duplicate targets or collisions with non-selected existing entries
	seenTargets := make(map[string]int, len(ops))
	hasConflicts := false
	for i := range ops {
		if ops[i].item.Conflict {
			hasConflicts = true
			continue
		}
		targetKey := strings.ToLower(ops[i].item.NewPath)
		seenTargets[targetKey]++
		if seenTargets[targetKey] > 1 {
			ops[i].item.Conflict = true
			ops[i].item.Error = "duplicate destination name"
			hasConflicts = true
			continue
		}
		if ops[i].item.Changed && !sourceSet[ops[i].item.NewPath] {
			if _, err := os.Stat(ops[i].dstAbs); err == nil {
				ops[i].item.Conflict = true
				ops[i].item.Error = "target already exists"
				hasConflicts = true
			}
		}
	}

	res := BatchRenameResult{
		Items:        make([]BatchRenameItem, len(ops)),
		HasConflicts: hasConflicts,
		Applied:      false,
	}
	for i, op := range ops {
		res.Items[i] = op.item
	}

	if req.DryRun || hasConflicts {
		return res, nil
	}

	// Two-phase rename prevents collisions when swapping names inside the same folder (e.g. a->b, b->a).
	tokenBuf := make([]byte, 4)
	_, _ = rand.Read(tokenBuf)
	tag := ".sss-ren-" + hex.EncodeToString(tokenBuf) + "-"

	type staged struct {
		tmpAbs string
		dstAbs string
		srcAbs string
		parent string
	}
	stagedList := make([]staged, 0, len(ops))
	dirtyParents := make(map[string]bool)

	for i, op := range ops {
		if !op.item.Changed {
			continue
		}
		tmpAbs := filepath.Join(filepath.Dir(op.srcAbs), fmt.Sprintf("%s%d", tag, i))
		if err := os.Rename(op.srcAbs, tmpAbs); err != nil {
			// Rollback previously staged items
			for _, st := range stagedList {
				_ = os.Rename(st.tmpAbs, st.srcAbs)
			}
			return res, err
		}
		stagedList = append(stagedList, staged{
			tmpAbs: tmpAbs,
			dstAbs: op.dstAbs,
			srcAbs: op.srcAbs,
			parent: op.parent,
		})
		dirtyParents[op.parent] = true
	}

	for _, st := range stagedList {
		if err := os.Rename(st.tmpAbs, st.dstAbs); err != nil {
			return res, err
		}
	}

	for p := range dirtyParents {
		s.Cache.Invalidate(m.ID, p)
		s.publishFSChanged(m.ID, p)
	}
	res.Applied = true
	return res, nil
}
