package core

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"text/template"
	"text/template/parse"
)

// checkedTextMost is how many bytes of text a template may handle in a check: what
// its functions are given, what they make and what is written out, all together.
const checkedTextMost = 1 << 20

// checkedText is what a template writes in a check, and counts what it handles.
type checkedText struct {
	out     strings.Builder
	handled int
}

func (c *checkedText) count(n int) error {
	if c.handled += n; c.handled > checkedTextMost {
		return errors.New("too much text for a check")
	}
	return nil
}

func (c *checkedText) Write(p []byte) (int, error) {
	if err := c.count(len(p)); err != nil {
		return 0, err
	}
	return c.out.Write(p)
}

// counted is a function of a template that counts the text it is given, before it does
// anything with it, and the text it gives. The next one can make that longer again, and
// one that gives little, such as trunc, can be handed a long text again and again.
func (c *checkedText) counted(function any) any {
	f := reflect.ValueOf(function)
	call := f.Call
	if f.Type().IsVariadic() {
		call = f.CallSlice
	}
	count := func(values []reflect.Value) {
		for _, v := range values {
			if err := c.count(textIn(v)); err != nil {
				panic(err) // Execute returns it as the function's error
			}
		}
	}
	return reflect.MakeFunc(f.Type(), func(args []reflect.Value) []reflect.Value {
		count(args)
		results := call(args)
		count(results)
		return results
	}).Interface()
}

// textIn is about how many bytes of text a value is when a function writes it out.
func textIn(v reflect.Value) (n int) {
	if v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.String:
		n = v.Len()
	case reflect.Map: // the message: a name and a short value for each field
		n = 50 * v.Len()
	case reflect.Slice:
		for i := range v.Len() {
			n += textIn(v.Index(i))
		}
	}
	return n
}

// FillForCheck fills a template to see what it writes. ok is false for one that
// fails, and for one that might not end or would need more memory than there is, as a
// template of a few bytes can: a config copied from somebody must not hang the check.
func FillForCheck(t *template.Template, data any) (text string, ok bool) {
	if t.Tree == nil || !endsSoon(t.Root, true) {
		return "", false
	}
	functions := template.FuncMap{ // the library's own that give text
		"print": fmt.Sprint, "printf": fmt.Sprintf, "println": fmt.Sprintln,
		"html": template.HTMLEscaper, "js": template.JSEscaper, "urlquery": template.URLQueryEscaper,
	}
	maps.Copy(functions, templateFuncs)
	var written checkedText
	for name, function := range functions {
		functions[name] = written.counted(function)
	}
	err := t.Funcs(functions).Execute(&written, data)
	return written.out.String(), err == nil
}

// endsSoon tells whether a template goes through the message at most once in any place:
// it calls no other template, and each range is over the message itself and in no other
// range. A range over anything else can be one over a number, which any expression may
// give, also the dot inside a with, and $ when it is set again.
func endsSoon(list *parse.ListNode, dotIsMessage bool) bool {
	if list == nil {
		return true
	}
	for _, node := range list.Nodes {
		ok := true
		switch n := node.(type) {
		case *parse.TemplateNode:
			ok = false
		case *parse.IfNode:
			ok = endsSoon(n.List, dotIsMessage) && endsSoon(n.ElseList, dotIsMessage)
		case *parse.WithNode:
			ok = endsSoon(n.List, false) && endsSoon(n.ElseList, dotIsMessage)
		case *parse.RangeNode:
			ok = dotIsMessage && isDot(n.Pipe) && endsSoon(n.List, false) && endsSoon(n.ElseList, dotIsMessage)
		}
		if !ok {
			return false
		}
	}
	return true
}

// isDot tells whether a pipeline is the dot alone, whatever variables it sets.
func isDot(p *parse.PipeNode) bool {
	if len(p.Cmds) != 1 || len(p.Cmds[0].Args) != 1 {
		return false
	}
	_, dot := p.Cmds[0].Args[0].(*parse.DotNode)
	return dot
}
