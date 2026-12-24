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

// checkedTextMost is how many bytes of text a template may make in a check, in its
// functions and written out, all together.
const checkedTextMost = 1 << 20

// checkedText is what a template writes in a check, and counts what it makes.
type checkedText struct {
	out  strings.Builder
	made int
}

func (c *checkedText) count(n int) error {
	if c.made += n; c.made > checkedTextMost {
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

// counted is a function of a template that counts the text it gives. The next one can
// make that longer again, so a few in a row can fill the memory.
func (c *checkedText) counted(function any) any {
	f := reflect.ValueOf(function)
	call := f.Call
	if f.Type().IsVariadic() {
		call = f.CallSlice
	}
	return reflect.MakeFunc(f.Type(), func(args []reflect.Value) []reflect.Value {
		results := call(args)
		if results[0].Kind() == reflect.String {
			if err := c.count(results[0].Len()); err != nil {
				panic(err) // Execute returns it as the function's error
			}
		}
		return results
	}).Interface()
}

// FillForCheck fills a template to see what it writes. ok is false for one that
// fails, and for one that might not end or would need more memory than there is, as a
// template of a few bytes can: a config copied from somebody must not hang the check.
func FillForCheck(t *template.Template, data any) (text string, ok bool) {
	if t.Tree == nil || !endsSoon(t.Root) {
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

// endsSoon tells whether a template goes through the message once at most: it calls no
// other template and has no more than one range, over the message itself. A range over
// anything else can be one over a number, which any expression may give, also the dot
// inside a with, and $ when it is set again.
func endsSoon(root *parse.ListNode) bool {
	ranges := 0
	var ends func(list *parse.ListNode, dotIsMessage bool) bool
	ends = func(list *parse.ListNode, dotIsMessage bool) bool {
		if list == nil {
			return true
		}
		for _, node := range list.Nodes {
			ok := true
			switch n := node.(type) {
			case *parse.TemplateNode:
				ok = false
			case *parse.IfNode:
				ok = ends(n.List, dotIsMessage) && ends(n.ElseList, dotIsMessage)
			case *parse.WithNode:
				ok = ends(n.List, false) && ends(n.ElseList, dotIsMessage)
			case *parse.RangeNode:
				ranges++
				ok = ranges == 1 && dotIsMessage && isDot(n.Pipe) && ends(n.List, false) && ends(n.ElseList, dotIsMessage)
			}
			if !ok {
				return false
			}
		}
		return true
	}
	return ends(root, true)
}

// isDot tells whether a pipeline is the dot alone, whatever variables it sets.
func isDot(p *parse.PipeNode) bool {
	if len(p.Cmds) != 1 || len(p.Cmds[0].Args) != 1 {
		return false
	}
	_, dot := p.Cmds[0].Args[0].(*parse.DotNode)
	return dot
}
