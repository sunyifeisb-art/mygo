package text

import (
	"testing"

	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

// TestSplitScripts gives each script of a paragraph its family, spaces
// and punctuation the script before them, and the Han characters of a
// paragraph with kana the Japanese family, keeping what spans set apart.
func TestSplitScripts(t *testing.T) {
	s := newSystem()
	s.DefineFamily("Mixed", ScriptFamilies{Base: "B", Latin: "L", Han: "H", Kana: "K"})
	type run struct {
		text, family, lang string
	}
	runs := func(text string, style Style, spans []Span) []run {
		rs := []rune(text)
		st, out := s.splitScripts(rs, style, spans)
		if st.Family != s.baseFamily(style.Family) {
			t.Errorf("%q: style family %q", text, st.Family)
		}
		var got []run
		from := 0
		for _, sp := range out {
			got = append(got, run{string(rs[from:sp.End]), sp.Family, sp.Lang})
			from = sp.End
		}
		return got
	}
	check := func(got []run, want ...run) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("run %d: got %q, want %q", i, got[i], want[i])
			}
		}
	}
	mixed := Style{Family: "Mixed", Size: 14}
	check(runs("「Hello world」你好，世界", mixed, nil),
		run{"「", "H", ""}, run{"Hello world", "L", ""}, run{"」你好，世界", "H", ""})
	check(runs("君の名は 2016", mixed, nil),
		run{"君の名は ", "K", "ja"}, run{"2016", "L", ""})
	check(runs("…", mixed, nil), run{"…", "B", ""})
	// A span of another family keeps it; one of the defined family splits.
	check(runs("ab中文", Style{Family: "X", Size: 14}, []Span{{End: 2, Family: "Mixed"}, {End: 4, Family: "Y"}}),
		run{"ab", "L", ""}, run{"中文", "Y", ""})
	if st, out := s.splitScripts([]rune("ab"), Style{Family: "X"}, nil); st.Family != "X" || out != nil {
		t.Errorf("a family not defined: %q %v", st.Family, out)
	}
}

// TestDefinedFamilyDraws lays out each script in its family's font, and
// lays text out anew as the family changes.
func TestDefinedFamilyDraws(t *testing.T) {
	s := newSystem()
	if err := s.RegisterFont(goregular.TTF, "MyGo Test Sans"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterFont(gomono.TTF, "MyGo Test Mono"); err != nil {
		t.Fatal(err)
	}
	s.DefineFamily("Mixed", ScriptFamilies{Base: "MyGo Test Sans", Latin: "MyGo Test Mono"})
	font := func(family string) *Font {
		return s.Layout(Params{Text: "Hi", Style: Style{Size: 20, Family: family}}).Lines[0].Glyphs[0].Font
	}
	if font("Mixed") != font("MyGo Test Mono") {
		t.Error("Latin is not drawn in the Latin family")
	}
	s.DefineFamily("Mixed", ScriptFamilies{Base: "MyGo Test Sans"})
	if font("Mixed") != font("MyGo Test Sans") {
		t.Error("Latin is not drawn in Base once the family changes")
	}
}
