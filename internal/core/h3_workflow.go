package core

import (
	"io/fs"
	"regexp"
	"strings"
	"unicode"
)

type H3WorkflowKind string

const (
	H3WorkflowStarter H3WorkflowKind = "starter"
	H3WorkflowSaved   H3WorkflowKind = "saved"
)

type H3WorkflowTarget struct {
	Kind H3WorkflowKind `json:"kind"`
	Name string         `json:"name"`
	ID   string         `json:"id"`
}

var h3WorkflowID = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (w H3WorkflowTarget) Valid() bool {
	if (w.Kind != H3WorkflowStarter && w.Kind != H3WorkflowSaved) || !h3WorkflowID.MatchString(w.ID) {
		return false
	}
	if !fs.ValidPath(w.Name) || !strings.HasSuffix(w.Name, ".json") || strings.Contains(w.Name, `\`) {
		return false
	}
	for _, part := range strings.Split(w.Name, "/") {
		if strings.HasPrefix(part, ".") || strings.IndexFunc(part, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}
