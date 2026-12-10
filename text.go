package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Control, bidi, zero-width, filler and tag characters (and lone surrogates) are shown as [U+XXXX]: no answer from a
// server and no pull request title ever writes an escape sequence or a bidi override to the terminal.
var hiddenRanges = [...][2]rune{
	{0x00, 0x1f}, {0x7f, 0x9f}, {0xad, 0xad}, {0x34f, 0x34f}, {0x61c, 0x61c}, {0x115f, 0x1160}, {0x17b4, 0x17b5},
	{0x180e, 0x180e}, {0x200b, 0x200f}, {0x2028, 0x202e}, {0x2060, 0x206f}, {0x3164, 0x3164}, {0xd800, 0xdfff},
	{0xfeff, 0xfeff}, {0xffa0, 0xffa0}, {0xfff9, 0xfffb}, {0xe0000, 0xe007f},
}

func isHidden(r rune) bool {
	for _, h := range hiddenRanges {
		if r >= h[0] && r <= h[1] {
			return true
		}
	}
	return false
}

// displayText is one line of untrusted text: tabs and line breaks become spaces, hidden characters [U+XXXX], bytes
// that are not UTF-8 [U+FFFD], and at most max code points are kept (then "...").
func displayText(s string, max int) string {
	var b strings.Builder
	n := 0
	for i := 0; i < len(s); {
		if n == max {
			b.WriteString("...")
			break
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == utf8.RuneError && size <= 1:
			b.WriteString("[U+FFFD]")
		case r >= 0x09 && r <= 0x0d:
			b.WriteByte(' ')
		case isHidden(r):
			fmt.Fprintf(&b, "[U+%04X]", r)
		default:
			b.WriteRune(r)
		}
		n++
	}
	return strings.TrimSpace(b.String())
}

var mdCodeReplacer = strings.NewReplacer("`", "'", "|", "/")

// mdCode is untrusted text as one Markdown code span: nothing in it can render, link, mention or close the span.
func mdCode(s string, max int) string {
	t := mdCodeReplacer.Replace(displayText(s, max))
	if t == "" {
		t = "?"
	}
	return "`" + t + "`"
}

// asciiJSON is v as two-space indented JSON with <, >, & and every non-ASCII character (and DEL) escaped as \uXXXX.
func asciiJSON(v any) (string, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		c := raw[i]
		if c < 0x7f {
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRune(raw[i:])
		i += size
		if r == utf8.RuneError && size <= 1 {
			r = utf8.RuneError
		}
		if r > 0xffff {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		} else {
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String(), nil
}

// billsError is a failure with a stable code; usage codes exit 2, every other code exits 1.
type billsError struct {
	code string
	msg  string
}

func (e *billsError) Error() string { return e.msg }

func newErr(code, format string, args ...any) error {
	return &billsError{code: code, msg: fmt.Sprintf(format, args...)}
}

var usageCodes = map[string]bool{
	"usage": true, "invalid_repo": true, "invalid_pr": true, "invalid_login": true, "invalid_sha": true,
	"invalid_env": true, "no_repo": true, "invalid_tx": true, "invalid_origin": true, "invalid_handle": true,
	"invalid_limit": true,
}

func errCode(err error) string {
	var be *billsError
	if errors.As(err, &be) {
		return be.code
	}
	return "internal"
}

func isUsageErr(err error) bool { return usageCodes[errCode(err)] }
