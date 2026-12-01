package dialog

import (
	"regexp"
	"strings"

	"github.com/jhjaggars/comebye/internal/goose"
)

// goose's dialogs (goose 1.61, drawn with cliclack): a select list at the
// bottom of the screen under a "◆" heading, one "│  ● label" or
// "│  ○ label" row per option, the filled dot on the highlighted one, closed
// by "└". The tool approval (GOOSE_MODE approve):
//
//	  ▸ shell
//	    command: echo hello
//	  Tool approval request
//	    { ... }
//	◆  Goose would like to call the above tool, do you allow?
//	│  ● Allow (Allow the tool call once)
//	│  ○ Always Allow
//	│  ○ Deny
//	│  ○ Cancel
//	└
//
// ↑/↓ move the highlight, Enter picks. A yes/no question draws both
// choices on one row ("│  ● Yes  / ○ No"); it is listed but answered with
// the key pad, since which keys toggle it was not checked.

const (
	// KindGooseSelect is a goose select list (the tool approval).
	KindGooseSelect = "goose_select"
	// KindGooseConfirm is a goose yes/no question.
	KindGooseConfirm = "goose_confirm"
)

var (
	gooseRowRe    = regexp.MustCompile(`^│\s+([●○])\s+(.+?)\s*$`)
	gooseInlineRe = regexp.MustCompile(`([●○])\s+([^/●○]+?)\s*(?:/|$)`)
	gooseDescRe   = regexp.MustCompile(`^(.+?)\s+\((.+)\)$`)
)

// detectGoose finds goose's open select list, nil when there is none.
func detectGoose(screen string) *Dialog {
	raw := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	ls := make([]string, 0, len(raw))
	for _, l := range raw {
		p, _, _ := splitStyled(l)
		ls = append(ls, strings.TrimRight(p, " \t"))
	}
	for len(ls) > 0 && strings.TrimSpace(ls[len(ls)-1]) == "" {
		ls = ls[:len(ls)-1]
	}
	if goose.Classify(strings.Join(ls, "\n")) != goose.Blocked {
		return nil
	}
	h := len(ls) - 1
	for h >= 0 && !strings.HasPrefix(strings.TrimSpace(ls[h]), "◆ ") {
		h--
	}
	if h < 0 {
		return nil
	}
	d := &Dialog{Kind: KindGooseSelect, Source: "screen", Agent: goose.Kind, Keys: KeysArrows, Selected: -1,
		Question: strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ls[h]), "◆"))}
	for _, l := range ls[h+1:] {
		t := strings.TrimSpace(l)
		m := gooseRowRe.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		if strings.Count(t, "●")+strings.Count(t, "○") > 1 {
			// "● Yes  / ○ No": a yes/no question on one row.
			d.Kind, d.Keys = KindGooseConfirm, KeysNone
			for _, im := range gooseInlineRe.FindAllStringSubmatch(strings.TrimPrefix(t, "│"), -1) {
				if im[1] == "●" {
					d.Selected = len(d.Options)
				}
				d.Options = append(d.Options, Option{Label: strings.TrimSpace(im[2])})
			}
			continue
		}
		o := Option{Label: m[2]}
		if dm := gooseDescRe.FindStringSubmatch(m[2]); dm != nil {
			o.Label, o.Description = dm[1], dm[2]
		}
		if m[1] == "●" {
			d.Selected = len(d.Options)
		}
		d.Options = append(d.Options, o)
	}
	if len(d.Options) < 2 {
		return nil
	}
	d.Answerable = d.Kind == KindGooseSelect && d.Selected >= 0
	// The tool call it asks about: from its "▸ tool" line down to the
	// request's JSON.
	for i := h - 1; i >= 0 && i >= h-contextAbove; i-- {
		t := strings.TrimSpace(ls[i])
		if strings.HasPrefix(t, "▸ ") {
			var detail []string
			for _, l := range ls[i:h] {
				if strings.TrimSpace(l) == "Tool approval request" {
					break
				}
				detail = append(detail, l)
			}
			if len(detail) > maxDetailLines {
				detail = detail[:maxDetailLines]
			}
			d.Title = strings.TrimPrefix(t, "▸ ")
			d.Detail = dedent(detail)
			break
		}
		if strings.HasPrefix(t, "◇ ") || strings.HasPrefix(t, "◆ ") {
			break // an earlier dialog: no tool call between
		}
	}
	return d
}

// detectGooseInput reads goose's input box (see package goose).
func detectGooseInput(screen string) Input {
	raw := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	for i, l := range raw {
		raw[i], _, _ = splitStyled(l)
	}
	text, ok := goose.Input(strings.Join(raw, "\n"))
	if !ok {
		return Input{}
	}
	return Input{Known: true, Busy: text != "", Text: clip(text)}
}
