//go:build ignore

// Licences prints the licence texts that go with each copy of the program: those
// of Go, of every module that is linked into a released binary, on any platform
// it is built for, and of the fonts. It fails when a module has none.
//
//	go run scripts/licences.go > THIRD_PARTY_LICENSES.txt
//
// The release workflow and the Dockerfile run it for the version they build.
package main

import (
	"bytes"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const intro = `Better ACARS Processor is under the GNU General Public License, version 3: see
the file LICENSE. Each copy of the program also holds code of Go and of the Go
modules named below, and two fonts, under the terms given with them. The source
code of a module is at https://pkg.go.dev/ followed by its name, in the version
that go.mod names. THIRD_PARTY_DATA.md has the terms of the decoder and the data.

This file is made by scripts/licences.go.
`

const fonts = "Fonts of the web interface"

// The platforms of .goreleaser.yaml. The image is built for some of them.
var platforms = []string{
	"linux/amd64", "linux/arm64", "linux/arm",
	"windows/amd64", "windows/arm64",
	"darwin/amd64", "darwin/arm64",
}

// AUTHORS says who the "authors" of a copyright line are, and ATTRIB holds the
// licence of code that a module took over.
// OFL is the licence of the fonts.
var licenceFile = regexp.MustCompile(`(?i)^((un)?licen[cs]e|copying|copyright|notice|patents|authors|attrib|third_party|ofl)`)

func main() {
	log.SetFlags(0)
	text, err := licences()
	if err != nil {
		log.Fatal(err)
	}
	if _, err := os.Stdout.Write(text); err != nil {
		log.Fatal(err)
	}
}

// licences makes the whole text. A text that several modules have is in it once,
// under all their names.
func licences() ([]byte, error) {
	folders, modules, err := linked()
	if err != nil {
		return nil, err
	}
	var texts []string
	names := map[string][]string{} // by text: the files that hold it
	for _, name := range slices.Sorted(maps.Keys(folders)) {
		files, err := os.ReadDir(folders[name])
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.IsDir() || path.Ext(f.Name()) == ".go" || !licenceFile.MatchString(f.Name()) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(folders[name], f.Name()))
			if err != nil {
				return nil, err
			}
			text := strings.Trim(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
			if names[text] == nil {
				texts = append(texts, text)
			}
			names[text] = append(names[text], name+": "+f.Name())
			delete(modules, name)
		}
	}
	if len(modules) > 0 {
		return nil, fmt.Errorf("no licence file in %v", slices.Sorted(maps.Keys(modules)))
	}

	var out bytes.Buffer
	out.WriteString(intro)
	for _, text := range texts {
		fmt.Fprintf(&out, "\n%s\n%s\n\n%s\n", strings.Repeat("=", 80), strings.Join(names[text], "\n"), text)
	}
	return out.Bytes(), nil
}

// linked returns the folder of each package that a release links and of each one
// above it in its module, by import path, and the names of the modules. A module
// may keep the licence of a part of it beside that part.
func linked() (folders map[string]string, modules map[string]bool, err error) {
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return nil, nil, err
	}
	folders = map[string]string{"Go": strings.TrimSpace(string(root))}
	modules = map[string]bool{"Go": true}
	folders[fonts], modules[fonts] = "web/assets/fonts", true
	for _, platform := range platforms {
		goos, goarch, _ := strings.Cut(platform, "/")
		list := exec.Command("go", "list", "-deps", "-f",
			"{{with .Module}}{{if not .Main}}{{$.ImportPath}}\t{{$.Dir}}\t{{.Path}}{{end}}{{end}}", ".")
		list.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
		list.Stderr = os.Stderr
		packages, err := list.Output()
		if err != nil {
			return nil, nil, err
		}
		for line := range strings.Lines(string(packages)) {
			field := strings.Split(strings.TrimSpace(line), "\t")
			if len(field) != 3 {
				continue
			}
			name, folder, module := field[0], field[1], field[2]
			modules[module] = true
			for folders[name] == "" {
				folders[name] = folder
				if name == module {
					break
				}
				name, folder = path.Dir(name), filepath.Dir(folder)
			}
		}
	}
	return folders, modules, nil
}
