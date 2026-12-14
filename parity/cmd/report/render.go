package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// pythonStatusOrder is the row order of the layer 1 status table.
var pythonStatusOrder = []string{
	StatusSame, StatusDiffers, StatusPending, StatusNotInGo,
	StatusInheritedNotInGo, StatusUnlisted, StatusInvalid,
}

var goldenOrder = []string{GoldenSame, GoldenDiffers, GoldenExempt, GoldenPending}

var laterLayers = [][2]string{
	{"5", "Adapters (contract clauses)"},
}

type table struct {
	head []string
	rows [][]string
}

func (t *table) add(cells ...string) { t.rows = append(t.rows, cells) }

func (t *table) markdown(w io.Writer) {
	fmt.Fprintf(w, "| %s |\n", strings.Join(t.head, " | "))
	seps := make([]string, len(t.head))
	for i := range seps {
		seps[i] = "---"
		if i > 0 {
			seps[i] = "---:"
		}
	}
	fmt.Fprintf(w, "| %s |\n", strings.Join(seps, " | "))
	for _, r := range t.rows {
		fmt.Fprintf(w, "| %s |\n", strings.Join(r, " | "))
	}
	fmt.Fprintln(w)
}

func (t *table) text(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "  %s\n", strings.Join(t.head, "\t"))
	for _, r := range t.rows {
		fmt.Fprintf(tw, "  %s\n", strings.Join(r, "\t"))
	}
	tw.Flush()
	fmt.Fprintln(w)
}

type section struct {
	title  string
	lines  []string // prose lines before the tables
	tables []*table
	notes  []string // bullet list after the tables (not errors), titled notesTitle
	// notesTitle heads notes; "" is layer 2's "Exempt by surface.yaml golden:".
	notesTitle string
	list       []string // error bullet list after the tables
}

func (s section) notesHead() string {
	if s.notesTitle == "" {
		return "Exempt by surface.yaml golden:"
	}
	return s.notesTitle
}

func buildSections(r *Result) []section {
	var secs []section

	// Layer 1.
	st := &table{head: []string{"Python status", "Items"}}
	for _, s := range pythonStatusOrder {
		if n := r.StatusCounts[s]; n > 0 || s == StatusSame || s == StatusDiffers || s == StatusPending || s == StatusNotInGo {
			st.add(s, fmt.Sprint(n))
		}
	}
	st.add("total", fmt.Sprint(r.PythonTotal))
	ph := &table{head: []string{"Pending phase", "Items"}}
	for p := 1; p <= 4; p++ {
		ph.add(fmt.Sprint(p), fmt.Sprint(r.PhaseCounts[p]))
	}
	gt := &table{head: []string{"Go items", "Items"}}
	gt.add("go target of an entry", fmt.Sprint(r.GoTargeted))
	gt.add("go_only", fmt.Sprint(r.GoOnlyListed))
	gt.add("go_only (inherited)", fmt.Sprint(r.GoOnlyInherit))
	gt.add("unlisted", fmt.Sprint(r.GoUnlisted))
	gt.add("total", fmt.Sprint(r.GoTotal))
	secs = append(secs, section{
		title: "Layer 1: interface",
		lines: []string{fmt.Sprintf("Same: %.1f%% (%d of %d Python items not marked not_in_go)",
			r.SamePercent(), r.SameCount, r.SameBase)},
		tables: []*table{st, ph, gt},
		list:   problemLines(r, 1),
	})

	// Layer 2.
	var l2lines []string
	if !r.GoResultsFound {
		l2lines = append(l2lines, "No Go results yet (parity/golden/go-results.json is absent): every case is pending (or exempt as not_in_go).")
	}
	gs := &table{head: []string{"Golden result", GoldenRoundTrip, GoldenDecodeOnly, "total"}}
	sum := func(c map[string]int) int {
		return c[GoldenSame] + c[GoldenDiffers] + c[GoldenExempt] + c[GoldenPending]
	}
	for _, s := range goldenOrder {
		gs.add(s, fmt.Sprint(r.GoldenKindCounts[GoldenRoundTrip][s]),
			fmt.Sprint(r.GoldenKindCounts[GoldenDecodeOnly][s]), fmt.Sprint(r.GoldenCounts[s]))
	}
	gs.add("total", fmt.Sprint(sum(r.GoldenKindCounts[GoldenRoundTrip])),
		fmt.Sprint(sum(r.GoldenKindCounts[GoldenDecodeOnly])), fmt.Sprint(r.GoldenTotal))
	tables := []*table{gs}
	for _, kind := range []string{GoldenRoundTrip, GoldenDecodeOnly} {
		byFrame := r.GoldenByFrame[kind]
		if len(byFrame) == 0 {
			continue
		}
		gf := &table{head: []string{"Frame (" + kind + ")", "Cases", "same", "differs", "exempt", "pending"}}
		for _, f := range sortedKeys(byFrame) {
			c := byFrame[f]
			gf.add(f, fmt.Sprint(sum(c)),
				fmt.Sprint(c[GoldenSame]), fmt.Sprint(c[GoldenDiffers]), fmt.Sprint(c[GoldenExempt]), fmt.Sprint(c[GoldenPending]))
		}
		tables = append(tables, gf)
	}
	secs = append(secs, section{
		title:  "Layer 2: wire bytes",
		lines:  l2lines,
		tables: tables,
		notes:  r.GoldenNotes,
		list:   problemLines(r, 2),
	})

	// Layer 3.
	secs = append(secs, casesSection(r))

	// Layer 3s.
	secs = append(secs, stageSection(r))

	// Layer 4.
	secs = append(secs, callsSection(r))

	// Layer 5.
	lt := &table{head: []string{"Layer", "Status"}}
	for _, l := range laterLayers {
		lt.add(l[0]+" "+l[1], "not started")
	}
	secs = append(secs, section{title: "Layer 5", tables: []*table{lt}})
	return secs
}

func problemLines(r *Result, layer int) []string {
	var out []string
	for _, p := range r.Problems {
		if p.Layer != layer {
			continue
		}
		if p.ID == "" {
			out = append(out, fmt.Sprintf("%s: %s", p.Class, p.Msg))
		} else {
			out = append(out, fmt.Sprintf("%s: `%s`: %s", p.Class, p.ID, p.Msg))
		}
	}
	return out
}

func header(r *Result) (title string, lines []string) {
	verdict := "PASS (0 errors)"
	if n := len(r.Problems); n > 0 {
		verdict = fmt.Sprintf("FAIL (%d error%s)", n, plural(n))
	}
	return "Parity report", []string{
		"Python: " + r.PythonSource,
		"Go: " + r.GoSource,
		"surface.yaml matches: " + r.MapPython,
		"Result: " + verdict,
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// writeMarkdown writes parity/report.md. Output depends only on the inputs.
func writeMarkdown(w io.Writer, r *Result) {
	title, lines := header(r)
	fmt.Fprintf(w, "# %s\n\n", title)
	for _, l := range lines {
		fmt.Fprintf(w, "- %s\n", l)
	}
	fmt.Fprintln(w)
	for _, s := range buildSections(r) {
		fmt.Fprintf(w, "## %s\n\n", s.title)
		for _, l := range s.lines {
			fmt.Fprintf(w, "%s\n\n", l)
		}
		for _, t := range s.tables {
			t.markdown(w)
		}
		if len(s.notes) > 0 {
			fmt.Fprintf(w, "%s (%d):\n\n", s.notesHead(), len(s.notes))
			for _, l := range s.notes {
				fmt.Fprintf(w, "- %s\n", l)
			}
			fmt.Fprintln(w)
		}
		if len(s.list) > 0 {
			fmt.Fprintf(w, "Errors (%d):\n\n", len(s.list))
			for _, l := range s.list {
				fmt.Fprintf(w, "- %s\n", l)
			}
			fmt.Fprintln(w)
		}
	}
}

// writeText writes the human-readable stdout form.
func writeText(w io.Writer, r *Result) {
	title, lines := header(r)
	fmt.Fprintf(w, "%s\n%s\n", title, strings.Repeat("=", len(title)))
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	fmt.Fprintln(w)
	for _, s := range buildSections(r) {
		fmt.Fprintf(w, "%s\n%s\n", s.title, strings.Repeat("-", len(s.title)))
		for _, l := range s.lines {
			fmt.Fprintln(w, l)
		}
		if len(s.lines) > 0 {
			fmt.Fprintln(w)
		}
		for _, t := range s.tables {
			t.text(w)
		}
		if len(s.notes) > 0 {
			fmt.Fprintf(w, "%s (%d):\n", s.notesHead(), len(s.notes))
			for _, l := range s.notes {
				fmt.Fprintf(w, "  - %s\n", l)
			}
			fmt.Fprintln(w)
		}
		if len(s.list) > 0 {
			fmt.Fprintf(w, "Errors (%d):\n", len(s.list))
			for _, l := range s.list {
				fmt.Fprintf(w, "  - %s\n", strings.ReplaceAll(l, "`", ""))
			}
			fmt.Fprintln(w)
		}
	}
}
