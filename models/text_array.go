package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
)

// TextArray is a Postgres text[] column. It is written as an array literal
// and read back from the driver's text form, so it needs no extra driver
// dependency. It marshals as a JSON array (never null).
type TextArray []string

func (a TextArray) Value() (driver.Value, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, s := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String(), nil
}

func (a *TextArray) Scan(src interface{}) error {
	var s string
	switch v := src.(type) {
	case nil:
		*a = TextArray{}
		return nil
	case []byte:
		s = string(v)
	case string:
		s = v
	case []string:
		*a = append(TextArray{}, v...)
		return nil
	default:
		return fmt.Errorf("TextArray: cannot scan %T", src)
	}
	out, err := parseTextArray(s)
	if err != nil {
		return err
	}
	*a = out
	return nil
}

// parseTextArray parses a one-dimensional Postgres array literal.
func parseTextArray(s string) (TextArray, error) {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, fmt.Errorf("TextArray: bad literal %q", s)
	}
	body := s[1 : len(s)-1]
	out := TextArray{}
	if body == "" {
		return out, nil
	}
	var cur strings.Builder
	quoted, inQuotes, escaped := false, false, false
	flush := func() {
		v := cur.String()
		if !quoted && v == "NULL" {
			v = ""
		}
		out = append(out, v)
		cur.Reset()
		quoted = false
	}
	for _, r := range body {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			inQuotes = !inQuotes
			quoted = true
		case r == ',' && !inQuotes:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out, nil
}

func (a TextArray) MarshalJSON() ([]byte, error) {
	if a == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]string(a))
}
