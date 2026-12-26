package review

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

func (r Report) Write(w io.Writer, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(r)
	}
	if format != "markdown" && format != "text" {
		return fmt.Errorf("unknown report format %q (use text, markdown or json)", format)
	}
	var b strings.Builder
	title, heading := "", ""
	if format == "markdown" {
		title = "# "
		heading = "## "
	}
	fmt.Fprintf(&b, "%sProduction review\n\n%s\n", title, r.Scope)
	if len(r.Stack) > 0 {
		fmt.Fprintf(&b, "Detected: %s\n", strings.Join(r.Stack, ", "))
	}
	if r.Truncated || r.Skipped > 0 {
		fmt.Fprintf(&b, "\nIncomplete scan: file limit reached=%t, paths skipped (hidden routes, unreadable, oversized or invalid)=%d\n", r.Truncated, r.Skipped)
	}
	if len(r.Findings) == 0 {
		b.WriteString("\nNo matching signals. Production readiness is unknown.\n")
	}
	for i, f := range r.Findings {
		evidence := strconv.QuoteToGraphic(f.Evidence)
		if format == "markdown" {
			evidence = "`" + strings.ReplaceAll(evidence, "`", "\\x60") + "`"
		}
		fmt.Fprintf(&b, "\n%s%d. %s (P%d)\n\nEvidence: %s (%s confidence)\n\nRisk: %s\n\nCheck: %s\n", heading, i+1, f.Check, f.Priority, evidence, f.Confidence, f.Consequence, f.Action)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
