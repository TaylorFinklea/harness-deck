// Package archify imports completed Archify viewers into a separate report tree.
// Receipts bind a set of bytes together. They do not authenticate the author or
// make the HTML safe to execute in the dashboard's origin.
package archify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"
	"unicode"
)

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var (
	digestPattern = regexp.MustCompile("^[0-9a-f]{64}$")
	idPattern     = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")
	titlePattern  = regexp.MustCompile(`(?is)<title\s*>(.*?)</title\s*>`)
)

// Ignore every path in the receipts, including the candidate and evidence paths.
type identity struct {
	SHA256 string
	Bytes  int64
}

type delivery struct {
	SchemaVersion                    int
	Command, Status, Type, ReceiptID string
	Specification, Artifact          identity
}

func (d delivery) valid() bool {
	switch d.Type {
	case "architecture", "workflow", "sequence", "dataflow", "lifecycle", "erd",
		"class", "tree", "timeline", "waterfall", "explainer":
	default:
		return false
	}
	return d.SchemaVersion == 1 && d.Command == "deliver" && d.Status == "current" &&
		idPattern.MatchString(d.ReceiptID) && digestPattern.MatchString(d.Specification.SHA256) &&
		d.Specification.Bytes > 0 && digestPattern.MatchString(d.Artifact.SHA256) &&
		d.Artifact.Bytes > 0 && d.Artifact.Bytes <= maxHTML
}

type stage struct {
	Status, Execution string
	ExitCode          *int
	Receipt           struct {
		delivery
		OK                            bool
		Provenance, DeliveryReceiptID string
	}
}

func (s stage) passed() bool {
	return s.Status == "pass" && s.ExitCode != nil && *s.ExitCode == 0 &&
		s.Receipt.OK && (s.Receipt.Status == "" || s.Receipt.Status == "pass")
}

func (s stage) checked(d delivery) bool {
	return s.passed() && s.Receipt.Provenance == "current" &&
		s.Receipt.DeliveryReceiptID == d.ReceiptID && s.Receipt.Artifact == d.Artifact
}

type finalize struct {
	SchemaVersion                     int
	Command, Status, Type, FinishedAt string
	OK                                bool
	Specification, Artifact           identity
	Stages                            map[string]stage
	BrowserCheck                      struct{ Requested, Ran bool }
}

// A compact summary lacks both the stage receipts and their delivery IDs.
// Only a full finalize can establish which delivery the passing gates checked.
func (f finalize) verify() (delivery, error) {
	if f.SchemaVersion != 1 || f.Command != "finalize" || !f.OK || f.Status != "pass" {
		return delivery{}, errors.New("expected a passing Archify v1 finalize receipt")
	}
	if _, err := time.Parse(time.RFC3339, f.FinishedAt); err != nil {
		return delivery{}, errors.New("invalid finalize finishedAt")
	}
	v, sent := f.Stages["validate"], f.Stages["deliver"]
	d := sent.Receipt.delivery
	// The embedded delivery has ok=true. Its on-disk counterpart has status=current.
	d.Status = "current"
	if !sent.passed() || !d.valid() || d.Type != f.Type || d.Specification != f.Specification || d.Artifact != f.Artifact {
		return delivery{}, errors.New("invalid or mismatched deliver gate")
	}
	if !v.passed() || v.Receipt.SchemaVersion != 1 || v.Receipt.Command != "validate" || v.Receipt.Specification != d.Specification {
		return delivery{}, errors.New("invalid or mismatched validate gate")
	}
	if !f.Stages["check"].checked(d) {
		return delivery{}, errors.New("invalid or mismatched check gate")
	}
	b := f.Stages["browser-check"]
	if d.Type == "explainer" && !f.BrowserCheck.Requested && !f.BrowserCheck.Ran &&
		b.Status == "not-run" && b.Execution == "not-requested" {
		return d, nil
	}
	if !f.BrowserCheck.Requested || !f.BrowserCheck.Ran || !b.checked(d) ||
		b.Receipt.SchemaVersion != 1 || b.Receipt.Command != "browser-check" || b.Receipt.Status != "pass" {
		return delivery{}, errors.New("invalid or mismatched browser-check gate")
	}
	return d, nil
}

func report(project string, d delivery, created string, viewer []byte) ([]byte, error) {
	if int64(len(viewer)) != d.Artifact.Bytes || digestOf(viewer) != d.Artifact.SHA256 {
		return nil, errors.New("HTML does not match delivery size or SHA-256")
	}
	match := titlePattern.FindSubmatch(viewer[:min(len(viewer), 64<<10)])
	if match == nil {
		return nil, errors.New("missing HTML title")
	}
	title := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, html.UnescapeString(string(match[1])))
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return nil, errors.New("empty HTML title")
	}
	if chars := []rune(title); len(chars) > 256 {
		title = string(chars[:255]) + "…"
	}
	description := fmt.Sprintf("Interactive Archify %s diagram.", d.Type)
	if d.Type == "explainer" {
		description = "Interactive Archify explainer."
	}
	return json.MarshalIndent(map[string]any{
		"schema": "harness-deck/report@1", "id": "archify-" + d.Artifact.SHA256,
		"project": project, "harness": "archify", "status": "done", "created": created,
		"kind": "archify", "tags": []string{"archify", d.Type}, "title": title,
		"blocks": []map[string]string{{"type": "archify", "digest": d.Artifact.SHA256, "description": description}},
	}, "", "  ")
}
