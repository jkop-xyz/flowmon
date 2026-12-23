package notify

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"text/template"
	"text/template/parse"
	"time"
	"unicode/utf8"
)

// Message Templates are written by users, so they are untrusted input. A template runs
// with a fixed set of functions, no sub-templates, a limit on the size of what it writes
// and of the strings it makes, and a limit on how long it runs. It sees only the Event
// kind's data value.
const (
	// MaxTitleSource and MaxBodySource cap what a user can save.
	MaxTitleSource = 500
	MaxBodySource  = 4000
	// maxTitleOutput and maxBodyOutput cap what a template may write.
	maxTitleOutput = 1000
	maxBodyOutput  = 8000
	// madePerOutput is how many times its output limit the strings a template's
	// functions make may add up to, written or not.
	madePerOutput = 4
	// renderTimeout is how long a user's template may run, and slotWait how long it may
	// wait for a slot to run in before that.
	renderTimeout = 250 * time.Millisecond
	slotWait      = 250 * time.Millisecond
	// maxRangeItems is how many items a template's ranges may go through in one run, all
	// together. What one item costs is bounded by the template's size, so this bounds
	// how long a run takes however much the Event holds.
	maxRangeItems = 500
	// rangeItemsFunc is the function check puts in front of each range's list, to charge
	// its length to maxRangeItems.
	rangeItemsFunc = "rangeItems"
)

// MessageOverride is a user's replacement for a kind's built-in title and body. An empty
// part keeps the built-in one.
type MessageOverride struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (o MessageOverride) empty() bool { return o.Title == "" && o.Body == "" }

// messageFuncs is every function a Message Template can call, besides the language's own
// and, as text/template lets Funcs replace them, a safe version of call and the
// languageStringFuncs. link writes the Flowmon address of a path, "" when there is no
// Public URL. execute charges what each of them makes to the run's budget.
func messageFuncs(link func(path string) string) template.FuncMap {
	if link == nil {
		link = func(string) string { return "" }
	}
	return template.FuncMap{
		"bytes": func(v any) (string, error) {
			f, err := number(v)
			return formatBytes(f), err
		},
		// rate takes bytes per second and writes bits per second.
		"rate": func(v any) (string, error) {
			f, err := number(v)
			return formatRate(f * 60), err
		},
		// duration takes a duration or a number of seconds.
		"duration": func(v any) (string, error) {
			if d, ok := v.(time.Duration); ok {
				return formatDuration(d), nil
			}
			f, err := number(v)
			return formatDuration(time.Duration(f * float64(time.Second))), err
		},
		// time takes a time, an RFC 3339 string or Unix seconds, and writes it in the
		// server's time zone, with an optional Go layout. A layout writes more than
		// itself, so its length is capped.
		"time": func(v any, layout ...string) (string, error) {
			t, err := timeOf(v)
			if err != nil {
				return "", err
			}
			l := "2006-01-02 15:04 MST"
			if len(layout) > 0 {
				l = layout[0]
			}
			if len(l) > maxTimeLayout {
				return "", fmt.Errorf("time: the layout is too long, the limit is %d characters", maxTimeLayout)
			}
			return t.In(time.Local).Format(l), nil
		},
		"link": link,
		// md is for text from elsewhere in a body: a device's name, a value from a Log Line.
		"md":   md,
		"call": func(...any) (string, error) { return "", errors.New("call is not available") },
	}
}

const maxTimeLayout = 64

// languageStringFuncs are the language's functions that make strings, which execute
// replaces with charged ones.
var languageStringFuncs = template.FuncMap{
	"print":    fmt.Sprint,
	"println":  fmt.Sprintln,
	"html":     template.HTMLEscaper,
	"js":       template.JSEscaper,
	"urlquery": template.URLQueryEscaper,
	"printf": func(format string, args ...any) (string, error) {
		if unsafeFormat.MatchString(format) {
			return "", errors.New("printf: a width or precision above 99 isn't allowed")
		}
		return fmt.Sprintf(format, args...), nil
	},
}

// budget is how many bytes the string functions of one run of a template may still make.
// A variable can hold what one made and pass it to the next, doubling it each time; and
// a running template can't be stopped. So they all draw on one budget.
type budget struct{ left int }

func (b *budget) take(n int) error {
	if n > b.left {
		b.left = 0
		return errTooLong
	}
	b.left -= n
	return nil
}

var (
	stringType = reflect.TypeFor[string]()
	errorType  = reflect.TypeFor[error]()
)

// charged returns f, a function that returns a string or a string and an error, with
// what it makes charged to b. A call whose string arguments alone are more than is left
// is refused before it runs. Any other f is returned as it is.
func charged(f any, b *budget) any {
	v := reflect.ValueOf(f)
	t := v.Type()
	if t.NumOut() == 0 || t.Out(0) != stringType {
		return f
	}
	in := make([]reflect.Type, t.NumIn())
	for i := range in {
		in[i] = t.In(i)
	}
	ft := reflect.FuncOf(in, []reflect.Type{stringType, errorType}, t.IsVariadic())
	return reflect.MakeFunc(ft, func(args []reflect.Value) []reflect.Value {
		result := func(s string, err error) []reflect.Value {
			e := reflect.New(errorType).Elem()
			if err != nil {
				e.Set(reflect.ValueOf(err))
			}
			return []reflect.Value{reflect.ValueOf(s), e}
		}
		if argLen(args) > b.left {
			return result("", errTooLong)
		}
		var out []reflect.Value
		if t.IsVariadic() {
			out = v.CallSlice(args)
		} else {
			out = v.Call(args)
		}
		if len(out) == 2 && !out[1].IsNil() {
			return result("", out[1].Interface().(error))
		}
		s := out[0].String()
		return result(s, b.take(len(s)))
	}).Interface()
}

// argLen is the length of the strings among args, and among a variadic function's
// trailing arguments.
func argLen(args []reflect.Value) int {
	n := 0
	for _, a := range args {
		for a.Kind() == reflect.Interface && !a.IsNil() {
			a = a.Elem()
		}
		switch a.Kind() {
		case reflect.String:
			n += a.Len()
		case reflect.Slice:
			if t := a.Type().Elem(); t == stringType || t.Kind() == reflect.Interface {
				for i := range a.Len() {
					n += argLen([]reflect.Value{a.Index(i)})
				}
			}
		}
	}
	return n
}

var unsafeFormat = regexp.MustCompile(`%[-+# 0\d.]*(\d{3,}|[*\[])`)

func number(v any) (float64, error) {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(rv.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(rv.Uint()), nil
	case reflect.Float32, reflect.Float64:
		return rv.Float(), nil
	}
	return 0, fmt.Errorf("%v is not a number", v)
}

func timeOf(v any) (time.Time, error) {
	switch t := v.(type) {
	case time.Time:
		return t, nil
	case string:
		if parsed, err := time.Parse(time.RFC3339, t); err == nil {
			return parsed, nil
		}
		return time.Time{}, fmt.Errorf("%q is not an RFC 3339 time", t)
	}
	f, err := number(v)
	return time.Unix(int64(f), 0), err
}

// limitedWriter fails once more than max bytes are written, or with cut set keeps the
// start of what is written, ending in "…", and drops the rest.
type limitedWriter struct {
	b    bytes.Buffer
	max  int
	cut  bool
	full bool
}

var errTooLong = errors.New("the message is too long")

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.full {
		return len(p), nil
	}
	if w.b.Len()+len(p) > w.max {
		if !w.cut {
			return 0, errTooLong
		}
		w.full = true
		w.b.Write(p)
		n := w.max - len("…")
		for n > 0 && !utf8.RuneStart(w.b.Bytes()[n]) {
			n--
		}
		w.b.Truncate(n)
		w.b.WriteString("…")
		return len(p), nil
	}
	return w.b.Write(p)
}

// check rejects what the functions above can't keep safe: sub-templates, numbers
// assigned to variables, loops inside loops, and loops over anything but a list or map. A loop over a
// number (`{{range .Bytes}}`) writes nothing, so the output limit doesn't stop it, and a
// running template can't be interrupted. So range is allowed only over a field the data
// type proves is a slice, array or map, and check makes each such range charge its
// list's length to the run's maxRangeItems. dot is the type of the data the template runs on.
func check(t *template.Template, dot reflect.Type) error {
	if len(t.Templates()) > 1 {
		return errors.New("define is not available")
	}
	var err error
	fail := func(e error) {
		if err == nil {
			err = e
		}
	}
	decl := func(p *parse.PipeNode) {
		if p == nil || len(p.Decl) == 0 {
			return
		}
		for _, c := range p.Cmds {
			for _, a := range c.Args {
				if _, ok := a.(*parse.NumberNode); ok {
					fail(errors.New("a number can't be assigned to a variable"))
				}
			}
		}
	}
	var walk func(n parse.Node, dot reflect.Type, inRange bool)
	walk = func(n parse.Node, dot reflect.Type, inRange bool) {
		switch n := n.(type) {
		case *parse.ListNode:
			if n != nil {
				for _, c := range n.Nodes {
					walk(c, dot, inRange)
				}
			}
		case *parse.ActionNode:
			decl(n.Pipe)
		case *parse.IfNode:
			decl(n.Pipe)
			walk(n.List, dot, inRange)
			walk(n.ElseList, dot, inRange)
		case *parse.WithNode:
			decl(n.Pipe)
			walk(n.List, fieldType(dot, n.Pipe), inRange)
			walk(n.ElseList, dot, inRange)
		case *parse.RangeNode:
			if inRange {
				fail(errors.New("a range can't be inside another range"))
				return
			}
			list := fieldType(dot, n.Pipe)
			if list == nil {
				fail(errors.New("range works only over a list field, such as {{range .Lines}}"))
				return
			}
			switch list.Kind() {
			case reflect.Slice, reflect.Array, reflect.Map:
				cmd := n.Pipe.Cmds[0]
				cmd.Args = append([]parse.Node{parse.NewIdentifier(rangeItemsFunc).SetTree(t.Tree).SetPos(cmd.Pos)}, cmd.Args...)
				walk(n.List, list.Elem(), true)
			default:
				fail(fmt.Errorf("range works only over a list, and this is a %s", list.Kind()))
				return
			}
			walk(n.ElseList, dot, inRange)
		case *parse.TemplateNode:
			fail(errors.New("template and block are not available"))
		}
	}
	walk(t.Tree.Root, dot, false)
	return err
}

// fieldType is the type a pipeline of one field reference on dot, such as .Device.Label,
// evaluates to, or nil when it isn't that or dot's type isn't known.
func fieldType(dot reflect.Type, p *parse.PipeNode) reflect.Type {
	if dot == nil || p == nil || len(p.Cmds) != 1 || len(p.Cmds[0].Args) != 1 {
		return nil
	}
	var idents []string
	switch a := p.Cmds[0].Args[0].(type) {
	case *parse.FieldNode:
		idents = a.Ident
	case *parse.DotNode:
	default:
		return nil
	}
	t := dot
	for _, id := range idents {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
			if t.Kind() == reflect.Interface {
				return nil
			}
			t = t.Elem()
		}
		if m, ok := t.MethodByName(id); ok {
			if m.Type.NumIn() != 1 || m.Type.NumOut() == 0 {
				return nil
			}
			t = m.Type.Out(0)
			continue
		}
		if t.Kind() != reflect.Struct {
			return nil
		}
		f, ok := t.FieldByName(id)
		if !ok {
			return nil
		}
		t = f.Type
	}
	return t
}

// executing holds a slot for each user's template running, so that runs cut off by the
// time limit, which can't be stopped, can't pile up. Built-in templates don't take one.
var executing = make(chan struct{}, 2)

// prepare parses one part of a message, name "title" or "body", with funcs charged to a
// budget of made bytes and to maxRangeItems, and checks it against data.
func prepare(name, text string, data any, funcs template.FuncMap, made int) (*template.Template, error) {
	b := &budget{left: made}
	all := template.FuncMap{}
	for _, set := range []template.FuncMap{languageStringFuncs, funcs} {
		for k, f := range set {
			all[k] = charged(f, b)
		}
	}
	items := maxRangeItems
	all[rangeItemsFunc] = func(v reflect.Value) (reflect.Value, error) {
		switch v.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map:
			if v.Len() > items {
				return v, fmt.Errorf("the lists ranged over hold more than %d items in all", maxRangeItems)
			}
			items -= v.Len()
		}
		return v, nil
	}
	t, err := template.New(name).Option("missingkey=error").Funcs(all).Parse(text)
	if err != nil {
		return nil, fmt.Errorf("the %s: %s", name, strings.TrimPrefix(err.Error(), "template: "))
	}
	if err := check(t, reflect.TypeOf(data)); err != nil {
		return nil, fmt.Errorf("the %s: %w", name, err)
	}
	return t, nil
}

// run executes t on data into w, with a panic returned as an error.
func run(t *template.Template, data any, w *limitedWriter) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the %s: %v", t.Name(), r)
		}
	}()
	if err := t.Execute(w, data); err != nil {
		return "", fmt.Errorf("the %s: %s", t.Name(), strings.TrimPrefix(err.Error(), "template: "))
	}
	return w.b.String(), nil
}

// execute fills in one part of a message from a user's template. It waits up to
// slotWait for a slot, then gives the template renderTimeout of its own to run.
func execute(name, text string, data any, funcs template.FuncMap, maxOut int) (string, error) {
	t, err := prepare(name, text, data, funcs, madePerOutput*maxOut)
	if err != nil {
		return "", err
	}
	select {
	case executing <- struct{}{}:
	case <-time.After(slotWait):
		return "", fmt.Errorf("the %s: other templates are still running, try again later", name)
	}
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-executing }()
		out, err := run(t, data, &limitedWriter{max: maxOut})
		done <- result{out, err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-time.After(renderTimeout):
		return "", fmt.Errorf("the %s: took too long to run", name)
	}
}

// executeBuiltin fills in one part of a message from a built-in template, which is
// trusted to be short, so it runs at once and never waits on users' templates. The Event's
// data may still be long; what is over the limit is cut, so the Event is always reported.
func executeBuiltin(name, text string, data any, funcs template.FuncMap, maxOut int) (string, error) {
	t, err := prepare(name, text, data, funcs, math.MaxInt)
	if err != nil {
		return "", err
	}
	return run(t, data, &limitedWriter{max: maxOut, cut: true})
}

// fill fills in both parts of m with exec.
func (m MessageTemplate) fill(exec func(name, text string, data any, funcs template.FuncMap, maxOut int) (string, error), funcs template.FuncMap, data any) (title, body string, err error) {
	title, err = exec("title", m.Title, data, funcs, maxTitleOutput)
	if err != nil {
		return "", "", err
	}
	body, err = exec("body", m.Body, data, funcs, maxBodyOutput)
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(title), strings.TrimSpace(body), nil
}

// renderWith fills in a user's message template with funcs.
func (m MessageTemplate) renderWith(funcs template.FuncMap, data any) (title, body string, err error) {
	return m.fill(execute, funcs, data)
}

// render fills in a built-in message template, without a Public URL.
func (m MessageTemplate) render(data any) (title, body string, err error) {
	return m.fill(executeBuiltin, messageFuncs(nil), data)
}

// with returns m with o's parts in place of its own.
func (m MessageTemplate) with(o MessageOverride) MessageTemplate {
	if o.Title != "" {
		m.Title = o.Title
	}
	if o.Body != "" {
		m.Body = o.Body
	}
	return m
}

// validate renders the override against the kind's sample, so a template that can't be
// parsed or run is refused on save.
func (k EventKind) validate(o MessageOverride, funcs template.FuncMap) error {
	if len(o.Title) > MaxTitleSource {
		return invalid("title", "the title is longer than %d characters", MaxTitleSource)
	}
	if len(o.Body) > MaxBodySource {
		return invalid("body", "the body is longer than %d characters", MaxBodySource)
	}
	for _, part := range []struct{ field, text string }{{"title", o.Title}, {"body", o.Body}} {
		if part.text == "" {
			continue
		}
		max := maxTitleOutput
		if part.field == "body" {
			max = maxBodyOutput
		}
		_, err := execute(part.field, part.text, k.Sample, funcs, max)
		if err != nil {
			return invalid(part.field, "%s", err.Error())
		}
	}
	return nil
}

// Placeholder is something a Message Template can use, with what it is for the example.
type Placeholder struct {
	// Name is how the template writes it, such as ".Device.Name".
	Name    string `json:"name"`
	Example string `json:"example"`
	// List says it holds several values, to loop over with range.
	List bool `json:"list,omitempty"`
}

// placeholders lists the fields and methods of a kind's data, from its sample.
func placeholders(sample any) []Placeholder {
	var out []Placeholder
	var walk func(prefix string, v reflect.Value, depth int)
	walk = func(prefix string, v reflect.Value, depth int) {
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			add(&out, prefix+"."+f.Name, v.Field(i), depth, walk)
		}
		for i := range t.NumMethod() {
			m := t.Method(i)
			if m.Type.NumIn() != 1 || m.Type.NumOut() != 1 {
				continue
			}
			add(&out, prefix+"."+m.Name, v.Method(i).Call(nil)[0], depth+1, walk)
		}
	}
	rv := reflect.ValueOf(sample)
	if rv.Kind() == reflect.Struct {
		walk("", rv, 0)
	}
	return out
}

func add(out *[]Placeholder, name string, v reflect.Value, depth int, walk func(string, reflect.Value, int)) {
	switch v.Kind() {
	case reflect.Struct:
		if depth < 2 {
			walk(name, v, depth+1)
		}
	case reflect.Slice, reflect.Array:
		*out = append(*out, Placeholder{Name: name, Example: clip(fmt.Sprint(v.Interface())), List: true})
	default:
		*out = append(*out, Placeholder{Name: name, Example: clip(fmt.Sprint(v.Interface()))})
	}
}

func clip(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}
