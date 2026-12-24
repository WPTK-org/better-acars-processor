package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// A setting tagged sendsto:"true" says where something is sent: an address, a
// host, a server, an endpoint, a broker, or which service a language model is.
// A secret that the file holds is sent to the destination of the object it is
// in, and so is what a ${NAME} or file: value stands for. So an edit that
// changes the destination of an object must not keep the secrets or the
// references of that object, or a session could point a receiver at another
// server and have the stored key sent there: they are entered again, as values.

// notDestination lists the text settings that have a name like a destination
// and are not one, with why. A test fails for a setting that is in neither.
var notDestination = map[string]string{ //nolint:gosec // G101 false positive: setting names (some say "Key" or "Secret") mapped to reasons, no credential
	"core.HTTPServerConfig.Address":                       "where this program listens",
	"core.ACARSProcessorSettings.AllowedPrivateAddresses": "the addresses a request may reach, a guard",
	"core.ACARSJSONConnection.Host":                       "a source that is read, nothing is sent to it",
	"core.LLMOpenAI.IdentityProviderID":                   "the name of an identity provider, sent with a sign-in to the service that is the destination",
	"annotators.Tar1090Annotator.PublicURL":               "a link shown to people, never requested",
	"annotators.ADSBProvider.PublicURL":                   "a link shown to people, never requested",
	"receivers.ForwardReceiver.InstanceID":                "the name of this instance",

	// The language model blocks. Provider, Auth, URL, Azure.ResourceName,
	// Azure.Cloud, AWS.Region, AWS.Profile (its region makes the Bedrock host name when Region is unset) and Google.Location are tagged: they decide which
	// service a key is sent to. The rest are decided here, one by one, so that a
	// new setting of a block has to be decided too.
	"core.LLMEndpoint.API":                     "which of the service's request formats is used, on the same address",
	"core.LLMEndpoint.APIKey":                  "the key itself, a secret that goes to the destination",
	"core.LLMEndpoint.APIKeyFile":              "where the key is read from, a secret that goes to the destination",
	"core.LLMEndpoint.Model":                   "a model of the service at the address; openclaw with Provider unset names the gateway at the same URL. It does change the host in two cases (an ARN with AWS.Region unset names the region; on Azure with a resource name, a claude- model or the messages API uses another of Microsoft's host names), but both stay on the provider's own domains under the same region or resource name, and tagging it would ask for the secrets again at every change of model",
	"core.LLMEndpoint.ReasoningEffort":         "a setting of the request",
	"core.LLMEndpoint.SystemPrompt":            "message text, not an address",
	"core.LLMEndpoint.UserPrompt":              "message text, not an address",
	"annotators.LLMAnnotator.SelectedFields":   "which fields of a message are sent, not where",
	"core.LLMAWS.AccessKeyID":                  "a credential that goes to the destination",
	"core.LLMAWS.SecretAccessKey":              "a secret that goes to the destination",
	"core.LLMAWS.SessionToken":                 "a secret that goes to the destination",
	"core.LLMAWS.RoleARN":                      "the role that is assumed, signed for the same region",
	"core.LLMAWS.ExternalID":                   "proof sent with the role, to the same region",
	"core.LLMAnthropic.FederationRuleID":       "which rule exchanges the identity token, at Anthropic's own sign-in",
	"core.LLMAnthropic.IdentityTokenFile":      "a file on this machine (a path setting)",
	"core.LLMAnthropic.OrganizationID":         "names the account, not a server",
	"core.LLMAnthropic.Profile":                "which profile of this machine is used, at Anthropic's own sign-in",
	"core.LLMAnthropic.ServiceAccountID":       "names the identity, not a server",
	"core.LLMAnthropic.WorkspaceID":            "names the workspace, not a server",
	"core.LLMAzure.CertificateFile":            "a file on this machine (a path setting)",
	"core.LLMAzure.CertificatePassword":        "a secret for the sign-in of the cloud chosen by Cloud",
	"core.LLMAzure.ClientID":                   "names the application at the sign-in of the cloud chosen by Cloud",
	"core.LLMAzure.ClientSecret":               "a secret for the sign-in of the cloud chosen by Cloud",
	"core.LLMAzure.FederatedTokenFile":         "a file on this machine (a path setting)",
	"core.LLMAzure.ManagedIdentityResourceID":  "names an identity of the machine's own identity service",
	"core.LLMAzure.Scope":                      "what the token is for, limited by the program to the model services",
	"core.LLMAzure.TenantID":                   "the directory at the sign-in of the cloud chosen by Cloud",
	"core.LLMGoogle.CredentialsFile":           "a file on this machine (a path setting)",
	"core.LLMGoogle.ImpersonateServiceAccount": "the account acted as, at Google's own sign-in",
	"core.LLMGoogle.Project":                   "a part of the path at Google's address, not the host",
	"core.LLMOpenAI.ServiceAccountID":          "names the identity, not a server",
	"core.LLMOpenAI.SubjectTokenFile":          "a file on this machine (a path setting)",
	"core.LLMSignIn.ClientID":                  "names the application at the service's own sign-in",
	"core.LLMSignIn.ClientSecret":              "a secret for the service's own sign-in",
}

// SendsTo tells whether the setting names where something is sent.
func (m member) sendsTo() bool { return m.Field.Tag.Get("sendsto") == "true" }

// A setting tagged readsfile:"true" holds a path whose file content the program
// sends to the destination of its object, as a key or a token. A session may not
// write a new value into one, for the reason it may not write a file: reference
// (see refguard.go).
func (m member) readsFile() bool { return m.Field.Tag.Get("readsfile") == "true" }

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

// sentSecret is a value an object holds that goes where the object sends: a
// literal secret, or a reference, which is read when the config is loaded and
// goes there as well. The session cannot write a reference, so one that has to be
// asked for again is asked for as the literal value.
type sentSecret struct {
	node *yaml.Node
	path []any
	ref  bool
	// reads is a path setting whose file is sent: held to the rules of a reference.
	reads bool
}

// sentObject is an object that has a destination: where it is sent, and the
// secrets that go there.
type sentObject struct {
	dest    map[string]string
	secrets []sentSecret
	// item is set for one in a list other than Steps: its name is its place in the
	// list, so in another version of the list the name can be another object's.
	item bool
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

// literal tells whether a scalar is a secret the file holds, or has a part of, and
// not only a reference to one.
func literal(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag != keptTag && n.ShortTag() != "!!null" && n.Value != "" && !keepsText(n.Value, true)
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

// readKeys is the setting that the loader reads each of the keys of a mapping
// into, by the position of the key. Of the keys that differ only in case it takes
// one, the exact name or else the first; the others are not in the answer.
func readKeys(ms []member, keys []*yaml.Node) map[int]member {
	at := map[string]int{}
	read := map[int]member{}
	for i, k := range keys {
		m, ok := find(ms, k.Value)
		if !ok {
			continue
		}
		if first, taken := at[m.Name]; taken {
			if k.Value != m.Name || keys[first].Value == m.Name {
				continue
			}
			delete(read, first)
		}
		at[m.Name], read[i] = i, m
	}
	return read
}

// sendObjects are the objects of a config tree that have a destination, by
// name. A step is named by its id, so that it is found again where it moved to.
func sendObjects(root *yaml.Node, stepIDs []string) map[string]*sentObject {
	out := map[string]*sentObject{}
	var walk func(n *yaml.Node, t reflect.Type, where string, pos []any, name string, cur *sentObject, rel string, nested, secret, reads bool, depth int)
	walk = func(n *yaml.Node, t reflect.Type, where string, pos []any, name string, cur *sentObject, rel string, nested, secret, reads bool, depth int) {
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
				walk(c, t, where, pos, name, cur, rel, nested, secret, reads, depth+1)
			}
		case yaml.MappingNode:
			keys, values := pairsOf(n, 0)
			switch t.Kind() {
			case reflect.Struct:
				ms := members(t, typeKey(t, where))
				for _, m := range ms {
					// A struct inside an object that has a destination is part of that
					// object: the key it holds goes with what its fields name too.
					if m.sendsTo() && (!nested || cur == nil) {
						inList := slices.ContainsFunc(pos[min(2, len(pos)):], func(part any) bool { _, is := part.(int); return is })
						cur, rel = &sentObject{dest: map[string]string{}, item: inList}, ""
						out[name] = cur
						break
					}
				}
				read := readKeys(ms, keys)
				for i, k := range keys {
					m, ok := read[i]
					if !ok {
						continue
					}
					v := values[i]
					for v.Kind == yaml.AliasNode && v.Alias != nil {
						v = v.Alias
					}
					if m.sendsTo() && cur != nil {
						switch v.Kind {
						case yaml.ScalarNode:
							cur.dest[rel+strings.ToLower(m.Name)] = v.Value
						case yaml.SequenceNode:
							// A list of addresses: one that is added, taken away or changed is another destination.
							var items []string
							for _, item := range v.Content {
								for item.Kind == yaml.AliasNode && item.Alias != nil {
									item = item.Alias
								}
								items = append(items, item.Value)
							}
							cur.dest[rel+strings.ToLower(m.Name)] = strings.Join(items, "\x00")
						}
					}
					walk(v, m.Field.Type, m.child(), append(slicesClip(pos), k.Value), name+"."+strings.ToLower(m.Name), cur, rel+strings.ToLower(m.Name)+".", v.Kind == yaml.MappingNode && m.Field.Type.Kind() == reflect.Struct, m.secret(), m.readsFile(), depth+1)
				}
			case reflect.Map:
				for i, k := range keys {
					walk(values[i], t.Elem(), where, append(slicesClip(pos), k.Value), name+"."+k.Value, cur, rel, false, secret, reads, depth+1)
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
				walk(c, t.Elem(), where, append(slicesClip(pos), i), label, cur, rel, false, secret, reads, depth+1)
			}
		case yaml.ScalarNode:
			switch {
			case cur == nil:
			case n.Tag != keptTag && isRef(n.Value):
				cur.secrets = append(cur.secrets, sentSecret{node: n, path: slicesClip(pos), ref: true})
			case reads && n.Tag != keptTag && n.ShortTag() != "!!null" && n.Value != "":
				cur.secrets = append(cur.secrets, sentSecret{node: n, path: slicesClip(pos), ref: true, reads: true})
			case secret && literal(n):
				cur.secrets = append(cur.secrets, sentSecret{node: n, path: slicesClip(pos)})
			}
		}
	}
	walk(root, reflect.TypeFor[Config](), "", nil, "", nil, "", false, false, false, 0)
	return out
}
