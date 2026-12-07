package petualangan

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SVG size limits (design.md D-PACK).
const (
	MaxComponentSVGBytes = 40960
	MaxBaseSVGBytes      = 81920
	maxSVGElements       = 2000
	maxSVGDepth          = 20
	maxSVGUses           = 50

	svgNS   = "http://www.w3.org/2000/svg"
	xlinkNS = "http://www.w3.org/1999/xlink"
	xmlNS   = "http://www.w3.org/XML/1998/namespace"
)

// SVGError says why artwork was refused.
type SVGError struct{ Reason string }

func (e *SVGError) Error() string { return "invalid svg: " + e.Reason }

func svgErr(reason string) error { return &SVGError{Reason: reason} }

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

var (
	svgElements = set(`svg g defs title desc path rect circle ellipse line polyline polygon
		linearGradient radialGradient stop clipPath use`)
	svgAttributes = set(`id class d x y x1 y1 x2 y2 cx cy r rx ry width height points viewBox
		preserveAspectRatio transform fill fill-opacity fill-rule stroke stroke-width stroke-opacity
		stroke-linecap stroke-linejoin stroke-miterlimit stroke-dasharray opacity offset stop-color
		stop-opacity gradientUnits gradientTransform spreadMethod fx fy clip-path clipPathUnits href
		xmlns version style`)
	svgStyleProps = set(`fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap
		stroke-linejoin stroke-miterlimit stroke-dasharray opacity stop-color stop-opacity clip-path`)
	fragmentRef = regexp.MustCompile(`^#[A-Za-z_][A-Za-z0-9_\-]*$`)
	localURL    = regexp.MustCompile(`^url\(#[A-Za-z_][A-Za-z0-9_\-]*\)$`)
	svgNumber   = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]+)?$`)
)

// CheckSVG accepts or refuses artwork against the allow-list; it never
// rewrites. The error is a *SVGError naming the first offence.
func CheckSVG(data []byte, maxBytes int) error {
	if len(data) > maxBytes {
		return svgErr("too_large")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return svgErr("not_svg")
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	upper := bytes.ToUpper(data)
	// Refused on the raw text, so no parser ever expands an entity.
	for _, banned := range []struct{ text, reason string }{
		{"<!DOCTYPE", "doctype"}, {"<!ENTITY", "entity"}, {"<![CDATA[", "cdata"},
	} {
		if bytes.Contains(upper, []byte(banned.text)) {
			return svgErr(banned.reason)
		}
	}

	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	dec.Entity = map[string]string{}
	elements, depth, roots := 0, 0, 0
	uses := &useGraph{holds: map[string]bool{}}
	first := true
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return svgErr("malformed")
		}
		isFirst := first
		first = false
		switch t := tok.(type) {
		case xml.ProcInst:
			if !isFirst || t.Target != "xml" {
				return svgErr("processing_instruction")
			}
		case xml.Directive:
			return svgErr("doctype")
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
				return svgErr("malformed")
			}
		case xml.StartElement:
			elements++
			depth++
			if depth == 1 {
				roots++
				if roots > 1 || t.Name.Local != "svg" || t.Name.Space != svgNS {
					return svgErr("not_svg")
				}
			}
			if t.Name.Space != svgNS || !svgElements[t.Name.Local] {
				return svgErr("element:" + t.Name.Local)
			}
			if elements > maxSVGElements {
				return svgErr("too_many_elements")
			}
			if depth > maxSVGDepth {
				return svgErr("too_deep")
			}
			if err := checkAttributes(t); err != nil {
				return err
			}
			if depth == 1 && !hasViewBox(t) {
				return svgErr("no_viewbox")
			}
			uses.open(t)
			if uses.count > maxSVGUses {
				return svgErr("too_many_uses")
			}
		case xml.EndElement:
			depth--
			uses.close()
		}
	}
	if roots != 1 || depth != 0 {
		return svgErr("not_svg")
	}
	if uses.nested() {
		return svgErr("use_nested")
	}
	return nil
}

// useGraph finds <use> chains. A use of something that holds another use
// multiplies at every level, so a few hundred bytes could draw billions of
// shapes on a child's phone (or loop for ever).
type useGraph struct {
	count   int
	stack   []string        // id of each open element, "" without one
	holds   map[string]bool // ids that are, or contain, a use
	targets []string
}

func (g *useGraph) open(t xml.StartElement) {
	id, target := "", ""
	for _, a := range t.Attr {
		switch {
		case a.Name.Local == "id" && a.Name.Space == "":
			id = a.Value
		case a.Name.Local == "href":
			target = strings.TrimPrefix(a.Value, "#")
		}
	}
	g.stack = append(g.stack, id)
	if t.Name.Local != "use" {
		return
	}
	g.count++
	g.targets = append(g.targets, target)
	for _, holder := range g.stack {
		if holder != "" {
			g.holds[holder] = true
		}
	}
}

func (g *useGraph) close() { g.stack = g.stack[:len(g.stack)-1] }

func (g *useGraph) nested() bool {
	for _, target := range g.targets {
		if g.holds[target] {
			return true
		}
	}
	return false
}

func checkAttributes(t xml.StartElement) error {
	seen := map[xml.Name]bool{}
	for _, a := range t.Attr {
		name := a.Name.Local
		switch a.Name.Space {
		case "":
		case "xmlns":
			name = "xmlns:" + a.Name.Local
		case xlinkNS, "xlink":
			name = "xlink:" + a.Name.Local
		case xmlNS, "xml":
			name = "xml:" + a.Name.Local
		}
		if seen[a.Name] {
			return svgErr("attr:" + name)
		}
		seen[a.Name] = true
		switch {
		case name == "xmlns:xlink":
			if a.Value != xlinkNS {
				return svgErr("attr:" + name)
			}
			continue
		case name == "xmlns":
			if a.Value != svgNS {
				return svgErr("attr:" + name)
			}
			continue
		case name == "href" || name == "xlink:href":
			if !fragmentRef.MatchString(a.Value) {
				return svgErr("href")
			}
			continue
		case a.Name.Space != "" || !svgAttributes[name]:
			return svgErr("attr:" + name)
		case name == "style":
			if !safeStyle(a.Value) {
				return svgErr("style")
			}
			continue
		}
		// A backslash is a CSS escape, which could spell url( unseen.
		if strings.Contains(a.Value, `\`) {
			return svgErr("attr:" + name)
		}
		if strings.Contains(strings.ToLower(a.Value), "url(") && !localURL.MatchString(a.Value) {
			return svgErr("url")
		}
	}
	return nil
}

func safeStyle(v string) bool {
	for _, decl := range strings.Split(v, ";") {
		decl = strings.TrimSpace(decl)
		if decl == "" {
			continue
		}
		prop, value, ok := strings.Cut(decl, ":")
		if !ok || !svgStyleProps[strings.TrimSpace(prop)] {
			return false
		}
		value = strings.TrimSpace(value)
		low := strings.ToLower(value)
		for _, bad := range []string{"expression", "@", `\`, "/*"} {
			if strings.Contains(low, bad) {
				return false
			}
		}
		if strings.Contains(low, "url(") && !localURL.MatchString(value) {
			return false
		}
	}
	return true
}

func hasViewBox(t xml.StartElement) bool {
	for _, a := range t.Attr {
		if a.Name.Space != "" || a.Name.Local != "viewBox" {
			continue
		}
		parts := strings.FieldsFunc(a.Value, func(r rune) bool {
			return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
		})
		if len(parts) != 4 {
			return false
		}
		var v [4]float64
		for i, p := range parts {
			if !svgNumber.MatchString(p) {
				return false
			}
			f, err := strconv.ParseFloat(p, 64)
			if err != nil {
				return false
			}
			v[i] = f
		}
		return v[2] > 0 && v[3] > 0
	}
	return false
}
