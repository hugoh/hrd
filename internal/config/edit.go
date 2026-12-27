package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// The config file is the user's: they comment and arrange it by hand, and may
// keep it in a dotfiles repo behind a symlink. So Save edits the entries that
// changed in place instead of writing the whole file anew.

const (
	tableRepos  = "repos"
	tableRoots  = "roots"
	entryKeyLen = 2 // an entry's table is [kind.name]
)

var errNotEditable = errors.New("config layout can't be edited in place")

// writeTarget returns the file to write for path: what it points to if it's a
// symlink (even a dangling one), so that saving doesn't replace the link.
func writeTarget(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}

	target, err := os.Readlink(path)
	if err != nil {
		return path
	}

	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}

	return target
}

// updateFile returns the contents of the config file at path changed to hold
// cfg, with everything unrelated to the change left as it is. It fails if there
// is no file yet, or if its layout (e.g. repos as inline tables) isn't one it
// can edit.
func updateFile(path string, cfg Config) ([]byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // trusted config path
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errNotEditable
		}

		return nil, fmt.Errorf("reading config: %w", err)
	}

	old, err := decode(data)
	if err != nil {
		return nil, err
	}

	doc, err := parseDocument(data)
	if err != nil {
		return nil, err
	}

	if err := editEntries(doc, tableRepos, old.Repos, cfg.Repos, repoFields); err != nil {
		return nil, err
	}

	if err := editEntries(doc, tableRoots, old.Roots, cfg.Roots, rootFields); err != nil {
		return nil, err
	}

	out := doc.apply()

	// The edits only cover repos and roots, and rely on the file's layout.
	// Make sure that the result says exactly what was asked for.
	got, err := decode(out)
	if err != nil {
		return nil, err
	}

	if !sameContents(got, cfg) {
		return nil, errNotEditable
	}

	return out, nil
}

func sameContents(a, b Config) bool {
	return maps.EqualFunc(a.Repos, b.Repos, func(x, y Repo) bool {
		return x.Path == y.Path && slices.Equal(x.Groups, y.Groups)
	}) && maps.EqualFunc(a.Roots, b.Roots, func(x, y Root) bool {
		return x.Path == y.Path && x.Depth == y.Depth && slices.Equal(x.Groups, y.Groups)
	}) && maps.EqualFunc(a.Aliases, b.Aliases, func(x, y AliasSpec) bool {
		return x.Command == y.Command && maps.Equal(x.Backends, y.Backends)
	}) && a.Settings == b.Settings
}

// field is one key of an entry with its value.
type field struct {
	key   string
	value any
}

func repoFields(r Repo) []field {
	return []field{{"path", r.Path}, {"groups", nonNil(r.Groups)}}
}

func rootFields(r Root) []field {
	return []field{{"path", r.Path}, {"depth", r.Depth}, {"groups", nonNil(r.Groups)}}
}

func nonNil(groups []string) []string {
	if groups == nil {
		return []string{}
	}

	return groups
}

// editEntries records the edits turning the entries of kind from old into
// updated.
func editEntries[T any](
	doc *document, kind string, old, updated map[string]T, fields func(T) []field,
) error {
	renames := findRenames(old, updated, func(entry T) any { return fields(entry)[0].value })
	removeEntries(doc, kind, old, updated, renames)

	for _, name := range slices.Sorted(maps.Keys(updated)) {
		oldName, renamed := renames[name]
		if !renamed {
			oldName = name
		}

		previous, exists := old[oldName]
		if !exists {
			if err := doc.addEntry(kind, name, fields(updated[name])); err != nil {
				return err
			}

			continue
		}

		if renamed {
			if err := doc.renameEntry(kind, oldName, name); err != nil {
				return err
			}
		}

		err := doc.updateEntry(kind, oldName, fields(previous), fields(updated[name]))
		if err != nil {
			return err
		}
	}

	return nil
}

// removeEntries drops the old entries that are neither kept nor renamed.
func removeEntries[T any](
	doc *document, kind string, old, updated map[string]T, renames map[string]string,
) {
	renamedFrom := slices.Collect(maps.Values(renames))

	for name := range old {
		if _, kept := updated[name]; !kept && !slices.Contains(renamedFrom, name) {
			doc.removeEntry(kind, name)
		}
	}
}

// findRenames maps the new names of renamed entries to their old ones: an
// added and a removed entry with the same path.
func findRenames[T any](old, updated map[string]T, pathOf func(T) any) map[string]string {
	removed := make(map[any]string)

	for name, entry := range old {
		if _, kept := updated[name]; !kept {
			removed[pathOf(entry)] = name
		}
	}

	renames := make(map[string]string)

	for _, name := range slices.Sorted(maps.Keys(updated)) {
		if _, exists := old[name]; exists {
			continue
		}

		path := pathOf(updated[name])
		if oldName, ok := removed[path]; ok {
			renames[name] = oldName

			delete(removed, path)
		}
	}

	return renames
}

// span is a range of bytes in the document.
type span struct{ start, end int }

// table is one [header] section of the document.
type table struct {
	path    []string
	keys    []span // the header's key parts
	lead    int    // where the comment directly above the header starts
	bodyEnd int    // end of the last line belonging to the header or a value
	end     int    // where the next section starts
	values  map[string]span
}

func (t table) isEntry(kind, name string) bool {
	return len(t.path) == entryKeyLen && t.path[0] == kind && t.path[1] == name
}

func (t table) within(kind, name string) bool {
	return len(t.path) >= entryKeyLen && t.path[0] == kind && t.path[1] == name
}

// document is a TOML file along with the edits to make to it.
type document struct {
	data   []byte
	tables []table
	edits  []edit
}

type edit struct {
	span

	text string
}

func parseDocument(data []byte) (*document, error) {
	doc := &document{data: data}

	var parser unstable.Parser

	parser.Reset(data)

	for parser.NextExpression() {
		expr := parser.Expression()

		switch expr.Kind { //nolint:exhaustive // the other kinds aren't top-level expressions
		case unstable.Table, unstable.ArrayTable:
			section := table{values: make(map[string]span)}

			for it := expr.Key(); it.Next(); {
				section.path = append(section.path, string(it.Node().Data))
				section.keys = append(section.keys, spanOf(it.Node().Raw))
			}

			section.lead = doc.leadStart(doc.lineStart(section.keys[0].start))
			section.bodyEnd = doc.lineEnd(section.keys[len(section.keys)-1].end)
			doc.tables = append(doc.tables, section)
		case unstable.KeyValue:
			if len(doc.tables) == 0 {
				continue
			}

			section := &doc.tables[len(doc.tables)-1]
			raw := spanOf(expr.Raw)
			section.bodyEnd = doc.lineEnd(raw.end)

			key := expr.Key()
			key.Next()

			if key.IsLast() {
				section.values[string(key.Node().Data)] = raw
			}
		}
	}

	if err := parser.Error(); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	for i := range doc.tables {
		doc.tables[i].end = len(data)
		if i+1 < len(doc.tables) {
			doc.tables[i].end = doc.tables[i+1].lead
		}
	}

	return doc, nil
}

func spanOf(r unstable.Range) span {
	return span{start: int(r.Offset), end: int(r.Offset + r.Length)}
}

func (d *document) lineStart(pos int) int {
	return bytes.LastIndexByte(d.data[:pos], '\n') + 1
}

// lineEnd returns the position after the line break ending pos's line.
func (d *document) lineEnd(pos int) int {
	if i := bytes.IndexByte(d.data[pos:], '\n'); i >= 0 {
		return pos + i + 1
	}

	return len(d.data)
}

// leadStart returns where the comment lines directly above pos start.
func (d *document) leadStart(pos int) int {
	for pos > 0 {
		prev := d.lineStart(pos - 1)
		if !bytes.HasPrefix(bytes.TrimSpace(d.data[prev:pos]), []byte("#")) {
			break
		}

		pos = prev
	}

	return pos
}

func (d *document) replace(at span, text string) {
	d.edits = append(d.edits, edit{span: at, text: text})
}

func (d *document) removeEntry(kind, name string) {
	for _, t := range d.tables {
		if t.within(kind, name) {
			d.replace(span{t.lead, d.sectionEnd(t)}, "")
		}
	}
}

// sectionEnd returns where t stops when it is removed: after its last value,
// the comment lines directly below that and the blank lines setting it off.
// Comments standing on their own further down aren't about t, and stay.
func (d *document) sectionEnd(t table) int {
	pos := t.bodyEnd

	skipLines := func(match func(line []byte) bool) {
		for pos < t.end {
			next := d.lineEnd(pos)
			if !match(bytes.TrimSpace(d.data[pos:next])) {
				return
			}

			pos = next
		}
	}

	skipLines(func(line []byte) bool { return bytes.HasPrefix(line, []byte("#")) })
	skipLines(func(line []byte) bool { return len(line) == 0 })

	return pos
}

func (d *document) renameEntry(kind, oldName, name string) error {
	key, err := encodeKey(name)
	if err != nil {
		return err
	}

	for _, t := range d.tables {
		if t.within(kind, oldName) {
			d.replace(t.keys[1], key)
		}
	}

	return nil
}

func (d *document) updateEntry(kind, name string, old, updated []field) error {
	for i, f := range updated {
		if reflect.DeepEqual(old[i].value, f.value) {
			continue
		}

		pos := slices.IndexFunc(d.tables, func(t table) bool { return t.isEntry(kind, name) })
		if pos < 0 {
			return errNotEditable
		}

		line, err := toml.Marshal(map[string]any{f.key: f.value})
		if err != nil {
			return fmt.Errorf("encoding config: %w", err)
		}

		if at, ok := d.tables[pos].values[f.key]; ok {
			d.replace(at, string(bytes.TrimSpace(line)))
		} else {
			d.insert(d.tables[pos].bodyEnd, string(line), false)
		}
	}

	return nil
}

// addEntry adds a table after the last one of its kind, or at the end.
func (d *document) addEntry(kind, name string, fields []field) error {
	key, err := encodeKey(name)
	if err != nil {
		return err
	}

	var text strings.Builder

	text.WriteString("[" + kind + "." + key + "]\n")

	for _, f := range fields {
		line, err := toml.Marshal(map[string]any{f.key: f.value})
		if err != nil {
			return fmt.Errorf("encoding config: %w", err)
		}

		text.Write(line)
	}

	pos := len(d.data)

	for _, t := range d.tables {
		if t.path[0] == kind {
			pos = t.bodyEnd
		}
	}

	d.insert(pos, text.String(), true)

	return nil
}

// insert adds text, made of whole lines, at pos. As a paragraph it is set off
// by a blank line.
func (d *document) insert(pos int, text string, paragraph bool) {
	before := d.data[:pos]

	if paragraph && len(bytes.TrimSpace(before)) > 0 && !bytes.HasSuffix(before, []byte("\n\n")) {
		text = "\n" + text
	}

	if len(before) > 0 && !bytes.HasSuffix(before, []byte("\n")) {
		text = "\n" + text
	}

	d.replace(span{pos, pos}, text)
}

func (d *document) apply() []byte {
	slices.SortStableFunc(d.edits, func(a, b edit) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.end, b.end))
	})

	var out bytes.Buffer

	pos := 0

	for _, e := range d.edits {
		out.Write(d.data[pos:max(pos, e.start)])
		out.WriteString(e.text)

		pos = max(pos, e.end)
	}

	out.Write(d.data[pos:])

	return out.Bytes()
}

// encodeKey returns name as a TOML key, quoted if necessary.
func encodeKey(name string) (string, error) {
	line, err := toml.Marshal(map[string]int{name: 0})
	if err != nil {
		return "", fmt.Errorf("encoding config: %w", err)
	}

	return string(bytes.TrimSuffix(line, []byte(" = 0\n"))), nil
}
