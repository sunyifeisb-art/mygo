package text

import (
	"strings"
	"unicode"
)

// ScriptFamilies are the family lists a family defined by DefineFamily
// draws each script with: Latin letters and digits, Han characters, and
// Japanese kana. A paragraph with kana in it is taken to be Japanese, and
// its Han characters take Kana too, as a Japanese line of lyrics should
// read in one font. A script left "" takes Base, which also draws what is
// of no script, as spaces and punctuation at the start of a paragraph;
// elsewhere those take the script before them, so that a space in an
// English sentence is as wide as its words' font has it.
type ScriptFamilies struct {
	Base, Latin, Han, Kana string
}

// DefineFamily makes name a family text can take as Style.Family or
// Span.Family, the whole of it, that draws each script of a paragraph
// with its own family list. A zero ScriptFamilies removes it. The layouts
// made before are made anew (Generation).
func (s *System) DefineFamily(name string, f ScriptFamilies) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" || s.scripted[name] == f {
		return
	}
	if f == (ScriptFamilies{}) {
		delete(s.scripted, name)
	} else {
		if s.scripted == nil {
			s.scripted = map[string]ScriptFamilies{}
		}
		s.scripted[name] = f
	}
	s.gen++
	clear(s.fonts)
	s.clearLayouts()
	clear(s.marks)
}

// baseFamily returns the family list a family stands for as a whole: its
// Base when DefineFamily defined it.
func (s *System) baseFamily(family string) string {
	if f, ok := s.scripted[strings.TrimSpace(family)]; ok {
		return f.Base
	}
	return family
}

type script uint8

const (
	scriptNone script = iota
	scriptLatin
	scriptHan
	scriptKana
)

// scriptOf returns the script a rune is drawn in by a defined family.
func scriptOf(r rune) script {
	switch {
	case r < 0x80:
		if r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			return scriptLatin
		}
		return scriptNone
	// The prolonged sound mark and the (semi-)voiced sound marks are of no
	// script in Unicode, but only Japanese writes them.
	case r == 0x30FC || r == 0xFF70 || r >= 0x3099 && r <= 0x309C:
		return scriptKana
	case unicode.In(r, unicode.Hiragana, unicode.Katakana):
		return scriptKana
	case isCJK(r):
		return scriptHan
	case unicode.Is(unicode.Latin, r):
		return scriptLatin
	}
	return scriptNone
}

// splitScripts returns the style and the spans a paragraph is shaped with
// once the families DefineFamily defined, of its style or of its spans,
// give way to those of each script. It returns style and spans as they
// are when none names one.
func (s *System) splitScripts(text []rune, style Style, spans []Span) (Style, []Span) {
	if len(s.scripted) == 0 {
		return style, spans
	}
	_, scripted := s.scripted[strings.TrimSpace(style.Family)]
	for _, sp := range spans {
		if _, ok := s.scripted[strings.TrimSpace(sp.Family)]; ok {
			scripted = true
		}
	}
	if !scripted {
		return style, spans
	}
	// The script of each rune, those of none taking the one before them,
	// or at the start the one after.
	scripts := make([]script, len(text))
	japanese := false
	last := scriptNone
	for i, r := range text {
		sc := scriptOf(r)
		if sc == scriptKana {
			japanese = true
		}
		if sc == scriptNone {
			sc = last
		} else if last == scriptNone {
			for j := i - 1; j >= 0 && scripts[j] == scriptNone; j-- {
				scripts[j] = sc
			}
		}
		scripts[i] = sc
		last = sc
	}
	out := make([]Span, 0, len(spans)+4)
	span, from := 0, 0
	for i := range text {
		for span < len(spans) && max(spans[span].End, from) <= i {
			from = max(spans[span].End, from)
			span++
		}
		var sp Span
		if span < len(spans) {
			sp = spans[span]
		}
		family := sp.Family
		if family == "" {
			family = style.Family
		}
		if f, ok := s.scripted[strings.TrimSpace(family)]; ok {
			family = f.Base
			sc := scripts[i]
			if japanese && sc == scriptHan {
				sc = scriptKana
			}
			switch {
			case sc == scriptLatin && f.Latin != "":
				family = f.Latin
			case sc == scriptHan && f.Han != "":
				family = f.Han
			case sc == scriptKana && f.Kana != "":
				family = f.Kana
			}
			if japanese && sc == scriptKana && sp.Lang == "" {
				sp.Lang = "ja"
			}
		}
		sp.Family, sp.End = family, i+1
		if n := len(out); n > 0 && sameSpan(out[n-1], sp) {
			out[n-1].End = i + 1
			continue
		}
		out = append(out, sp)
	}
	style.Family = s.baseFamily(style.Family)
	return style, out
}

// sameSpan reports whether two spans style their runes alike.
func sameSpan(a, b Span) bool {
	a.End = b.End
	return a == b
}
