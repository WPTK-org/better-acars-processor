package config

import (
	"fmt"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// A setting tagged sendsto:"true" says where something is sent: an address, a
// host, a server, an endpoint, a broker, or which service a language model is.
// A secret that the file holds is sent to the destination of the object it is
// in. So an edit that changes the destination of an object must not keep the
// secrets of that object, or a session could point a receiver at another server
// and have the stored key sent there: the secrets are entered again.

// notDestination lists the text settings that have a name like a destination
// and are not one, with why. A test fails for a setting that is in neither.
var notDestination = map[string]string{
	"core.HTTPServerConfig.Address":                       "where this program listens",
	"core.ACARSProcessorSettings.AllowedPrivateAddresses": "the addresses a request may reach, a guard",
	"core.ACARSJSONConnection.Host":                       "a source that is read, nothing is sent to it",
	"core.LLMOpenAI.IdentityProviderID":                   "the name of an identity provider, sent with a sign-in to the service that is the destination",
	"annotators.Tar1090Annotator.PublicURL":               "a link shown to people, never requested",
	"annotators.ADSBProvider.PublicURL":                   "a link shown to people, never requested",
	"receivers.ForwardReceiver.InstanceID":                "the name of this instance",
}

// SendsTo tells whether the setting names where something is sent.
func (m member) sendsTo() bool { return m.Field.Tag.Get("sendsto") == "true" }

// SecretNeededError is an edit that moves an object to another destination
// while it keeps the secrets the object held, or that keeps a secret there is
// none of. Paths are the secrets to enter again.
type SecretNeededError struct {
	Index int
	Paths [][]any
}

func (e *SecretNeededError) Error() string {
	var names []string
	for _, p := range e.Paths {
		names = append(names, pathText(p))
	}
	return "enter again: " + strings.Join(names, ", ")
}

// sentSecret is a literal secret an object holds.
type sentSecret struct {
	node *yaml.Node
	path []any
}

// sentObject is an object that has a destination: where it is sent, and the
// secrets that go there.
type sentObject struct {
	dest    map[string]string
	secrets []sentSecret
}

// sameDest tells whether two objects send to the same place.
func sameDest(a, b *sentObject) bool {
	if len(a.dest) != len(b.dest) {
		return false
	}
	for name, value := range a.dest {
		if other, ok := b.dest[strings.ToLower(name)]; !ok || other != value {
			return false
		}
	}
	return true
}

// literal tells whether a scalar is a secret the file holds, not a reference to one.
func literal(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag != keptTag && n.ShortTag() != "!!null" && n.Value != "" && !keepsText(n.Value)
}

// pairsOf are the keys and values of a mapping with what it merges written out,
// as the decoder reads it.
func pairsOf(m *yaml.Node, depth int) (keys, values []*yaml.Node) {
	own := map[string]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if !isMerge(m.Content[i]) {
			own[m.Content[i].Value] = true
			keys, values = append(keys, m.Content[i]), append(values, m.Content[i+1])
		}
	}
	for i := 0; i+1 < len(m.Content) && depth < 8; i += 2 {
		if !isMerge(m.Content[i]) {
			continue
		}
		sources := []*yaml.Node{m.Content[i+1]}
		if sources[0].Kind == yaml.SequenceNode {
			sources = sources[0].Content
		}
		for _, source := range sources {
			for source.Kind == yaml.AliasNode {
				source = source.Alias
			}
			if source.Kind != yaml.MappingNode {
				continue
			}
			ks, vs := pairsOf(source, depth+1)
			for j, k := range ks {
				if !own[k.Value] {
					own[k.Value] = true
					keys, values = append(keys, k), append(values, vs[j])
				}
			}
		}
	}
	return keys, values
}

// sendObjects are the objects of a config tree that have a destination, by
// name. A step is named by its id, so that it is found again where it moved to.
func sendObjects(root *yaml.Node, stepIDs []string) map[string]*sentObject {
	out := map[string]*sentObject{}
	var walk func(n *yaml.Node, t reflect.Type, where string, pos []any, name string, cur *sentObject, rel string, nested, secret bool, depth int)
	walk = func(n *yaml.Node, t reflect.Type, where string, pos []any, name string, cur *sentObject, rel string, nested, secret bool, depth int) {
		for n.Kind == yaml.AliasNode && n.Alias != nil {
			n = n.Alias
		}
		for t != nil && t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if depth > 40 || t == nil {
			return
		}
		switch n.Kind {
		case yaml.DocumentNode:
			for _, c := range n.Content {
				walk(c, t, where, pos, name, cur, rel, nested, secret, depth+1)
			}
		case yaml.MappingNode:
			keys, values := pairsOf(n, 0)
			switch t.Kind() {
			case reflect.Struct:
				ms := members(t, typeKey(t, where))
				for _, m := range ms {
					// A struct inside an object that has a destination is part of that
					// object: the key it holds goes with what its fields name too.
					if m.sendsTo() && !(nested && cur != nil) {
						cur, rel = &sentObject{dest: map[string]string{}}, ""
						out[name] = cur
						break
					}
				}
				for i, k := range keys {
					m, ok := find(ms, k.Value)
					if !ok {
						continue
					}
					v := values[i]
					for v.Kind == yaml.AliasNode && v.Alias != nil {
						v = v.Alias
					}
					if m.sendsTo() && cur != nil && v.Kind == yaml.ScalarNode {
						cur.dest[rel+strings.ToLower(m.Name)] = v.Value
					}
					walk(v, m.Field.Type, m.child(), append(slicesClip(pos), k.Value), name+"."+strings.ToLower(m.Name), cur, rel+strings.ToLower(m.Name)+".", v.Kind == yaml.MappingNode && m.Field.Type.Kind() == reflect.Struct, m.secret(), depth+1)
				}
			case reflect.Map:
				for i, k := range keys {
					walk(values[i], t.Elem(), where, append(slicesClip(pos), k.Value), name+"."+k.Value, cur, rel, false, secret, depth+1)
				}
			}
		case yaml.SequenceNode:
			if t.Kind() != reflect.Slice && t.Kind() != reflect.Array {
				return
			}
			for i, c := range n.Content {
				label := fmt.Sprintf("%s[%d]", name, i)
				if len(pos) == 1 && isSteps(pos[0]) && i < len(stepIDs) {
					label = name + "[" + stepIDs[i] + "]"
				}
				walk(c, t.Elem(), where, append(slicesClip(pos), i), label, cur, rel, false, secret, depth+1)
			}
		case yaml.ScalarNode:
			if cur != nil && secret && literal(n) {
				cur.secrets = append(cur.secrets, sentSecret{node: n, path: slicesClip(pos)})
			}
		}
	}
	walk(root, reflect.TypeFor[Config](), "", nil, "", nil, "", false, false, 0)
	return out
}
