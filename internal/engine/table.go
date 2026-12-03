package engine

import (
	"sort"
	"strings"
)

// Table renders the feature-by-engine table in Markdown from the drivers' own
// answers. The copy kept in the documents is this output and nothing else, so
// the table cannot say something the program does not.
func Table(drivers []Driver) string {
	drivers = append([]Driver(nil), drivers...)
	sort.Slice(drivers, func(i, j int) bool { return drivers[i].Info().ID < drivers[j].Info().ID })

	var b strings.Builder
	b.WriteString("| Feature |")
	for _, d := range drivers {
		b.WriteString(" " + cell(d.Info().Name) + " |")
	}
	b.WriteString("\n|---|")
	for range drivers {
		b.WriteString("---|")
	}
	b.WriteString("\n")

	for _, f := range sharedFeatures {
		b.WriteString("| " + cell(f.Title) + " |")
		for _, d := range drivers {
			b.WriteString(" " + answerCell(d.Declaration()[f.ID]) + " |")
		}
		b.WriteString("\n")
	}

	for _, owner := range drivers {
		for _, f := range owner.OwnFeatures() {
			b.WriteString("| " + cell(f.Title) + " |")
			for _, d := range drivers {
				switch {
				case d.Info().ID != owner.Info().ID:
					b.WriteString(" no |")
				case f.Note != "":
					b.WriteString(" yes: " + cell(f.Note) + " |")
				default:
					b.WriteString(" yes |")
				}
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

func answerCell(a Answer) string {
	var word string
	switch a.Support {
	case Supported:
		word = "yes"
	case NotSupported:
		word = "no"
	case Differs:
		word = "differs"
	default:
		return "unanswered"
	}
	if a.Note == "" {
		return word
	}
	return word + ": " + cell(a.Note)
}

// cell makes a text safe inside one Markdown table cell.
func cell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}
