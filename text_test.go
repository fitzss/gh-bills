package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDisplayTextMarksHiddenCharacters(t *testing.T) {
	got := displayText(hostile, 500)
	want := "Fix [U+001B][31mred[U+001B][2J[U+202E]evil[U+2066]x[U+200B][U+009B] next <script>alert(1)</script> `tick` | pipe"
	if got != want {
		t.Fatalf("displayText:\n got %q\nwant %q", got, want)
	}
	assertSafeTerminal(t, got)
	// Line and paragraph separators, a soft hyphen, a BOM, the Arabic letter mark, a tag character, a Hangul filler.
	for _, r := range []rune{0x2028, 0x2029, 0xad, 0xfeff, 0x61c, 0xe0041, 0x3164, 0x202a, 0x2069, 0x85} {
		if out := displayText("a"+string(r)+"b", 10); !strings.HasPrefix(out, "a[U+") {
			t.Fatalf("U+%04X was not marked: %q", r, out)
		}
	}
}

func TestDisplayTextCapsAndRepairs(t *testing.T) {
	if got := displayText(strings.Repeat("x", 130), 120); got != strings.Repeat("x", 120)+"..." {
		t.Fatalf("cap: %q", got)
	}
	if got := displayText(strings.Repeat("x", 120), 120); got != strings.Repeat("x", 120) {
		t.Fatalf("exactly max: %q", got)
	}
	if got := displayText("a\xffb\xc0", 10); got != "a[U+FFFD]b[U+FFFD]" {
		t.Fatalf("invalid UTF-8: %q", got)
	}
	if got := displayText(" \t\r\n caf\xc3\xa9 \n", 20); got != "caf\xc3\xa9" {
		t.Fatalf("trim: %q", got)
	}
}

func TestMdCodeNeverRenders(t *testing.T) {
	cases := map[string]string{
		"`x|y`":                 "`'x/y'`",
		"":                      "`?`",
		"<img src=x>":           "`<img src=x>`",
		"@octocat [x](y)":       "`@octocat [x](y)`",
		"a\x1b[1mb" + rlo + "c": "`a[U+001B][1mb[U+202E]c`",
		strings.Repeat("y", 90): "`" + strings.Repeat("y", 80) + "...`",
	}
	for in, want := range cases {
		if got := mdCode(in, 80); got != want {
			t.Fatalf("mdCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestASCIIJSONEscapesEverythingOutsideASCII(t *testing.T) {
	title := "<script>" + rlo + "\xc3\xa9" + string(rune(0x1f600)) + "\x7f\x1b"
	s, err := asciiJSON(map[string]any{"title": title, "n": 1.5})
	if err != nil {
		t.Fatal(err)
	}
	assertASCII(t, s)
	contains(t, s, uEsc(0x3c)+"script"+uEsc(0x3e), uEsc(0x202e), uEsc(0xe9), uEsc(0xd83d)+uEsc(0xde00), uEsc(0x7f), uEsc(0x1b))
	var back map[string]any
	if err := json.Unmarshal([]byte(s), &back); err != nil {
		t.Fatal(err)
	}
	if back["title"] != title {
		t.Fatalf("round trip: %q", back["title"])
	}
}

func TestErrorCodesMapToExitCodes(t *testing.T) {
	if !isUsageErr(newErr("invalid_sha", "x")) || isUsageErr(newErr("timeout", "x")) {
		t.Fatal("usage codes")
	}
	if errCode(nil) != "internal" {
		t.Fatal("nil error code")
	}
}
