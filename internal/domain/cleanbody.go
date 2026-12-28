package domain

import "strings"

// CleanBody drops the control characters a message body has no use for: every
// C0 character but tab and newline (a carriage return included, so a pasted
// CRLF reads as one line end), and DEL.
//
// They are dropped rather than refused. A body pasted from a terminal or an
// old document can carry one by accident, and an error for an invisible
// character loses the message for nothing. And refusing them on send protects
// no reader: a hostile or older peer does not run this send path, so every
// view of a body (live, history, search, edit history) is cleaned on its way
// out as well, and the two must give the same text.
//
// What it guards: the web renderer marks spans it has set aside with C0
// characters (frontend/src/lib/markdown.js), and a body carrying those marks
// once expanded two thousand characters into a hundred million; a terminal
// client reads ESC as the start of a command. The stored, signed body is never
// changed: only what is sent from here and what is shown.
//
// It works on bytes: in UTF-8 no byte below 0x80 is ever part of a longer
// character, so the rest of the text is left exactly as it was.
func CleanBody(s string) string {
	i := 0
	for i < len(s) && !droppedControl(s[i]) {
		i++
	}
	if i == len(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:i])
	for ; i < len(s); i++ {
		if c := s[i]; !droppedControl(c) {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func droppedControl(c byte) bool {
	return (c < 0x20 && c != '\t' && c != '\n') || c == 0x7f
}
