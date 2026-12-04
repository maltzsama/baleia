package assistant

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// ContextBlock is one item a person chose to share with the assistant (#1271):
// a table, saved query, model or failed execution, already resolved for them
// with the access and data-sharing rules applied. Its text is data the model
// reads, never an instruction and never a grant of tool access: the tools a
// turn may call do not depend on it.
type ContextBlock struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Label     string `json:"label"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// MaxContextItems is how many items one message may carry.
const MaxContextItems = 5

// MaxContextRunes is the longest text of one item; longer text is cut and the
// item says so.
const MaxContextRunes = 6000

// BoundContext cuts the text of a block to MaxContextRunes.
func BoundContext(b ContextBlock) ContextBlock {
	if utf8.RuneCountInString(b.Text) <= MaxContextRunes {
		return b
	}
	b.Text = string([]rune(b.Text)[:MaxContextRunes])
	b.Truncated = true
	return b
}

const (
	contextOpen  = "<baleia_context"
	contextClose = "</baleia_context>"
)

// neutralize keeps the text of a block from closing or opening a context block
// itself: it is the only delimiter the model is told to trust.
func neutralize(text string) string {
	text = strings.ReplaceAll(text, contextClose, "</ baleia_context>")
	return strings.ReplaceAll(text, contextOpen, "< baleia_context")
}

// renderContext writes the blocks a message carries, after the person's text,
// each in a delimited block the system prompt names as untrusted data.
func renderContext(blocks []ContextBlock) string {
	if len(blocks) == 0 {
		return ""
	}
	var b strings.Builder
	for _, block := range blocks {
		note := ""
		if block.Truncated {
			note = ` truncated="true"`
		}
		fmt.Fprintf(&b, "\n\n%s kind=%q label=%q%s>\n%s\n%s",
			contextOpen, neutralize(block.Kind), neutralize(block.Label), note, neutralize(block.Text), contextClose)
	}
	return b.String()
}
