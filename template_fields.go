package main

import (
	"strings"
	"text/template/parse"
)

// templateFields lists the fields a receiver template looks up in the message,
// in order: the name in {{ index . "name" }}, and as written, such as
// ".A.B", a lookup without index, which finds no field. A template that does
// not parse, which the config check reports, has none.
func templateFields(name, text string) (fields []string) {
	parsed, err := parseTemplate(name, text)
	if err != nil || parsed.Tree == nil {
		return nil
	}
	// atRoot is whether dot is still the message, which with and range change.
	var walk func(node parse.Node, atRoot bool)
	walkList := func(list *parse.ListNode, atRoot bool) {
		if list == nil {
			return
		}
		for _, node := range list.Nodes {
			walk(node, atRoot)
		}
	}
	walkBranch := func(b parse.BranchNode, atRoot, inside bool) {
		walk(b.Pipe, atRoot)
		walkList(b.List, inside)
		walkList(b.ElseList, atRoot)
	}
	walk = func(node parse.Node, atRoot bool) {
		switch n := node.(type) {
		case *parse.ActionNode:
			walk(n.Pipe, atRoot)
		case *parse.IfNode:
			walkBranch(n.BranchNode, atRoot, atRoot)
		case *parse.WithNode:
			walkBranch(n.BranchNode, atRoot, false)
		case *parse.RangeNode:
			walkBranch(n.BranchNode, atRoot, false)
		case *parse.PipeNode:
			if n != nil {
				for _, command := range n.Cmds {
					walk(command, atRoot)
				}
			}
		case *parse.CommandNode:
			if field, ok := indexedField(n.Args, atRoot); ok {
				fields = append(fields, field)
			}
			for _, arg := range n.Args {
				walk(arg, atRoot)
			}
		case *parse.ChainNode:
			walk(n.Node, atRoot)
		case *parse.FieldNode:
			if atRoot {
				fields = append(fields, "."+strings.Join(n.Ident, "."))
			}
		case *parse.VariableNode:
			// $ is the message everywhere.
			if n.Ident[0] == "$" && len(n.Ident) > 1 {
				fields = append(fields, "."+strings.Join(n.Ident[1:], "."))
			}
		}
	}
	walkList(parsed.Root, true)
	return fields
}

// indexedField is the name in "index . name" or "index $ name".
func indexedField(args []parse.Node, atRoot bool) (string, bool) {
	if len(args) < 3 {
		return "", false
	}
	if function, ok := args[0].(*parse.IdentifierNode); !ok || function.Ident != "index" {
		return "", false
	}
	switch message := args[1].(type) {
	case *parse.DotNode:
		if !atRoot {
			return "", false
		}
	case *parse.VariableNode:
		if len(message.Ident) != 1 || message.Ident[0] != "$" {
			return "", false
		}
	default:
		return "", false
	}
	field, ok := args[2].(*parse.StringNode)
	if !ok {
		return "", false
	}
	return field.Text, true
}
