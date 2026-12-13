package discord

import (
	"bufio"
	"errors"
	"io"
	"strconv"
)

// skimFrame reads a gateway payload too large to keep (review 20, D1). It
// keeps the opcode, the sequence and the event name, and from the data only
// a top-level "id" or "guild_id" string, so the runner knows which guild to
// fetch over REST instead; everything else is read and dropped as it comes,
// never held. Failing the connection instead would wedge it: Discord replays
// the same dispatch on every resume. The websocket's read limit (the hard
// cap) bounds what is read at all.
func skimFrame(r io.Reader) (frame, error) {
	sk := &skimmer{r: bufio.NewReaderSize(r, 32<<10)}
	f, err := sk.frame()
	if err != nil {
		return frame{}, errFrame
	}
	// Anything after the object other than space is a malformed frame.
	if b, err := sk.next(); err != io.EOF || b != 0 {
		return frame{}, errFrame
	}
	return f, nil
}

type skimmer struct {
	r *bufio.Reader
}

var errSkim = errors.New("skim")

// next is the next byte that is not JSON whitespace; 0 and io.EOF at the end.
func (s *skimmer) next() (byte, error) {
	for {
		b, err := s.r.ReadByte()
		if err != nil {
			return 0, err
		}
		switch b {
		case ' ', '\t', '\n', '\r':
			continue
		}
		return b, nil
	}
}

func (s *skimmer) expect(want byte) error {
	b, err := s.next()
	if err != nil || b != want {
		return errSkim
	}
	return nil
}

// str reads a string whose opening quote was read, keeping at most keep
// bytes of it; ok is false when it was longer. Escapes are kept raw: the
// values kept here (keys, names, ids) never need them.
func (s *skimmer) str(keep int) (string, bool, error) {
	var out []byte
	ok := true
	for {
		b, err := s.r.ReadByte()
		if err != nil {
			return "", false, errSkim
		}
		switch {
		case b == '"':
			return string(out), ok, nil
		case b == '\\':
			e, err := s.r.ReadByte()
			if err != nil {
				return "", false, errSkim
			}
			ok = false // an escaped value is not one of the plain ones kept
			_ = e
		case b < 0x20:
			return "", false, errSkim
		default:
			if len(out) < keep {
				out = append(out, b)
			} else {
				ok = false
			}
		}
	}
}

// scalar reads a number, true, false or null whose first byte is first, up
// to the delimiter, which it leaves unread. At most 32 bytes.
func (s *skimmer) scalar(first byte) (string, error) {
	out := []byte{first}
	for {
		b, err := s.r.ReadByte()
		if err == io.EOF {
			return string(out), nil
		}
		if err != nil {
			return "", errSkim
		}
		switch b {
		case ',', '}', ']', ' ', '\t', '\n', '\r':
			_ = s.r.UnreadByte()
			return string(out), nil
		}
		if len(out) >= 32 {
			return "", errSkim
		}
		out = append(out, b)
	}
}

// skip reads and drops one value whose first byte is first. Nesting is
// counted, not recursed into, so depth costs nothing.
func (s *skimmer) skip(first byte) error {
	switch first {
	case '"':
		_, _, err := s.str(0)
		return err
	case '{', '[':
	default:
		_, err := s.scalar(first)
		return err
	}
	depth := 1
	for depth > 0 {
		b, err := s.r.ReadByte()
		if err != nil {
			return errSkim
		}
		switch b {
		case '"':
			if _, _, err := s.str(0); err != nil {
				return err
			}
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return nil
}

// frame reads the payload object.
func (s *skimmer) frame() (frame, error) {
	var f frame
	f.skipped = true
	if err := s.expect('{'); err != nil {
		return f, err
	}
	sawOp := false
	for first := true; ; first = false {
		b, err := s.next()
		if err != nil {
			return f, errSkim
		}
		if b == '}' && first {
			break
		}
		if !first {
			if b == '}' {
				break
			}
			if b != ',' {
				return f, errSkim
			}
			if b, err = s.next(); err != nil {
				return f, errSkim
			}
		}
		if b != '"' {
			return f, errSkim
		}
		key, _, err := s.str(16)
		if err != nil {
			return f, err
		}
		if err := s.expect(':'); err != nil {
			return f, err
		}
		v, err := s.next()
		if err != nil {
			return f, errSkim
		}
		switch key {
		case "op", "s":
			txt, err := s.scalar(v)
			if err != nil {
				return f, err
			}
			if txt == "null" {
				continue
			}
			n, err := strconv.ParseInt(txt, 10, 64)
			if err != nil {
				return f, errSkim
			}
			if key == "op" {
				f.Op, sawOp = int(n), true
			} else {
				f.S = &n
			}
		case "t":
			if v != '"' {
				if err := s.skip(v); err != nil {
					return f, err
				}
				continue
			}
			name, ok, err := s.str(64)
			if err != nil {
				return f, err
			}
			if ok {
				f.T = &name
			}
		case "d":
			if v != '{' {
				if err := s.skip(v); err != nil {
					return f, err
				}
				continue
			}
			if err := s.data(&f); err != nil {
				return f, err
			}
		default:
			if err := s.skip(v); err != nil {
				return f, err
			}
		}
	}
	if f.guild == "" && f.T != nil && *f.T == "GUILD_CREATE" {
		f.guild = f.dataID // a guild's own id is its "id"
	}
	if !sawOp || f.Op != opDispatch || f.T == nil || !eventNameRe.MatchString(*f.T) || f.S == nil || *f.S <= 0 {
		return f, errSkim
	}
	return f, nil
}

// data reads the dispatch's data object, whose brace was read, keeping a
// top-level "guild_id", or failing that "id", when it is a snowflake.
func (s *skimmer) data(f *frame) error {
	var id, guild string
	for first := true; ; first = false {
		b, err := s.next()
		if err != nil {
			return errSkim
		}
		if b == '}' {
			break
		}
		if !first {
			if b != ',' {
				return errSkim
			}
			if b, err = s.next(); err != nil {
				return errSkim
			}
		}
		if b != '"' {
			return errSkim
		}
		key, _, err := s.str(16)
		if err != nil {
			return err
		}
		if err := s.expect(':'); err != nil {
			return err
		}
		v, err := s.next()
		if err != nil {
			return errSkim
		}
		if (key == "id" || key == "guild_id") && v == '"' {
			val, ok, err := s.str(20)
			if err != nil {
				return err
			}
			if ok && snowflake(val) {
				if key == "id" {
					id = val
				} else {
					guild = val
				}
			}
			continue
		}
		if err := s.skip(v); err != nil {
			return err
		}
	}
	f.guild, f.dataID = guild, id
	return nil
}
