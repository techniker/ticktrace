// Command gen turns Meinberg's official MIB files into Go OID and enum
// tables (objects_gen.go). It is the only code that imports gosmi, so the
// shipped binary never links a MIB parser.
//
// It runs from the meinberg package directory (as go generate does) and reads
// mibs/official and mibs/ietf relative to the working directory.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sleepinggenius2/gosmi"
	"github.com/sleepinggenius2/gosmi/models"
	"github.com/sleepinggenius2/gosmi/types"
)

// emitModules are the device modules whose objects are generated.
var emitModules = []string{"MBG-SNMP-LTNG-MIB", "MEINBERG-OS-MIB", "MBG-SNMP-LT-MIB"}

// loadModules must all load; MBG-SNMP-ROOT-MIB only provides the OID roots.
var loadModules = append([]string{"MBG-SNMP-ROOT-MIB"}, emitModules...)

var definitionsRe = regexp.MustCompile(`(?m)^\s*([A-Za-z][A-Za-z0-9-]*)\s+DEFINITIONS\b`)

// trapModule and trapParent locate the LANTIME-NG notifications whose
// numbers the device reports as pending alarms (mbgLtNgListOfPendingAlarms).
const (
	trapModule = "MBG-SNMP-LTNG-MIB"
	trapParent = "mbgLtNgTraps"
)

type trap struct {
	Number            uint64
	Name, Description string
}

type object struct {
	Name, Module, OID, Kind, Description string
	Enum                                 []models.NamedNumber
	arcs                                 []uint64
}

func main() {
	out := flag.String("out", "objects_gen.go", "output file")
	flag.Parse()
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(out string) error {
	tmp, err := os.MkdirTemp("", "meinberg-mibs-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := stageOfficial(filepath.Join("mibs", "official"), tmp); err != nil {
		return err
	}
	ietf, err := filepath.Abs(filepath.Join("mibs", "ietf"))
	if err != nil {
		return err
	}

	gosmi.Init()
	defer gosmi.Exit()
	gosmi.AppendPath(tmp)
	gosmi.AppendPath(ietf)
	// Only the modules we need are loaded; unrelated Meinberg files that gosmi
	// cannot parse are never touched, so they cannot break generation.
	for _, m := range loadModules {
		if _, err := gosmi.LoadModule(m); err != nil {
			return fmt.Errorf("load %s: %w", m, err)
		}
	}

	var objs []object
	for _, m := range emitModules {
		mod, err := gosmi.GetModule(m)
		if err != nil {
			return fmt.Errorf("module %s: %w", m, err)
		}
		// Only scalars and table columns carry values. Table and row nodes are
		// not-accessible containers and are skipped.
		before := len(objs)
		for _, n := range mod.GetNodes() {
			if n.Kind != types.NodeScalar && n.Kind != types.NodeColumn {
				continue
			}
			objs = append(objs, convert(m, n.Name, n.Oid, n.Description, n.Type))
		}
		if len(objs) == before {
			return fmt.Errorf("module %s yielded no objects", m)
		}
	}
	sort.Slice(objs, func(i, j int) bool {
		a, b := objs[i].arcs, objs[j].arcs
		for k := 0; k < len(a) && k < len(b); k++ {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return objs[i].Name < objs[j].Name
	})
	seenOID, seenName := map[string]string{}, map[string]string{}
	for _, o := range objs {
		if p, ok := seenOID[o.OID]; ok {
			return fmt.Errorf("duplicate OID %s: %s and %s", o.OID, p, o.Name)
		}
		if p, ok := seenName[o.Name]; ok {
			return fmt.Errorf("duplicate object name %s (%s)", o.Name, p)
		}
		seenOID[o.OID], seenName[o.Name] = o.Name, o.Module
	}

	traps, err := ltngTraps()
	if err != nil {
		return err
	}

	src, err := render(objs, traps)
	if err != nil {
		return err
	}
	return os.WriteFile(out, src, 0o644)
}

// ltngTraps returns the notifications directly under mbgLtNgTraps, by
// number, with their DESCRIPTION trimmed and whitespace-normalised.
func ltngTraps() ([]trap, error) {
	mod, err := gosmi.GetModule(trapModule)
	if err != nil {
		return nil, fmt.Errorf("module %s: %w", trapModule, err)
	}
	parent, err := mod.GetNode(trapParent)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", trapParent, err)
	}
	var out []trap
	seen := map[uint64]string{}
	for _, n := range mod.GetNodes(types.NodeNotification) {
		if len(n.Oid) != len(parent.Oid)+1 || n.Oid[:len(parent.Oid)].String() != parent.Oid.String() {
			continue
		}
		num := uint64(n.Oid[len(n.Oid)-1])
		if p, ok := seen[num]; ok {
			return nil, fmt.Errorf("duplicate trap number %d: %s and %s", num, p, n.Name)
		}
		seen[num] = n.Name
		out = append(out, trap{Number: num, Name: n.Name, Description: strings.Join(strings.Fields(n.Description), " ")})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no notifications under %s", trapParent)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// stageOfficial copies each .mib into dst named after the module it defines,
// because gosmi resolves modules by file name. When two files define the same
// module the first in file-name order wins.
func stageOfficial(src, dst string) error {
	files, err := filepath.Glob(filepath.Join(src, "*.mib"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		m := definitionsRe.FindSubmatch(b)
		if m == nil {
			continue
		}
		target := filepath.Join(dst, string(m[1]))
		if _, err := os.Stat(target); err == nil {
			continue
		}
		if err := os.WriteFile(target, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func convert(module, name string, oid types.Oid, desc string, t *models.Type) object {
	o := object{
		Name:        name,
		Module:      module,
		OID:         oid.String(),
		Description: strings.Join(strings.Fields(desc), " "),
		Kind:        kindOf(t),
	}
	for _, a := range oid {
		o.arcs = append(o.arcs, uint64(a))
	}
	if o.Kind == "KindEnum" {
		o.Enum = append(o.Enum, t.Enum.Values...)
		sort.Slice(o.Enum, func(i, j int) bool { return o.Enum[i].Value < o.Enum[j].Value })
	}
	return o
}

// kindOf maps a gosmi type to the generated Kind constant name. Counter32,
// Gauge32 and TimeTicks share gosmi's Unsigned32 base type, so they are told
// apart by SMI type name.
func kindOf(t *models.Type) string {
	if t == nil {
		return "KindOther"
	}
	switch t.BaseType {
	case types.BaseTypeEnum:
		if t.Enum != nil && len(t.Enum.Values) > 0 {
			return "KindEnum"
		}
		return "KindOther"
	case types.BaseTypeInteger32, types.BaseTypeInteger64:
		return "KindInteger"
	case types.BaseTypeUnsigned32:
		// TimeTicks detection is by SMI type name only.
		if t.Name == "TimeTicks" {
			return "KindTimeticks"
		}
		return "KindUnsigned"
	case types.BaseTypeUnsigned64:
		return "KindCounter64"
	case types.BaseTypeOctetString:
		return "KindString"
	case types.BaseTypeObjectIdentifier:
		return "KindOID"
	}
	return "KindOther"
}

func constName(name string) string {
	return "OID" + strings.ToUpper(name[:1]) + name[1:]
}

func render(objs []object, traps []trap) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by internal/snmp/meinberg/gen from the official Meinberg MIBs. DO NOT EDIT.\n\n")
	b.WriteString("package meinberg\n\n")
	b.WriteString("// Object identifiers of every scalar and table column in the generated MIB modules.\nconst (\n")
	for _, o := range objs {
		fmt.Fprintf(&b, "\t%s = %q\n", constName(o.Name), o.OID)
	}
	b.WriteString(")\n\n")
	b.WriteString("// generatedObjects is sorted by OID.\nvar generatedObjects = []Object{\n")
	for _, o := range objs {
		fmt.Fprintf(&b, "\t{Name: %q, Module: %q, OID: %s, Kind: %s, Description: %s", o.Name, o.Module, constName(o.Name), o.Kind, strconv.Quote(o.Description))
		if len(o.Enum) > 0 {
			b.WriteString(", Enum: map[int64]string{")
			for _, e := range o.Enum {
				fmt.Fprintf(&b, "%d: %q, ", e.Value, e.Name)
			}
			b.WriteString("}")
		}
		b.WriteString("},\n")
	}
	b.WriteString("}\n\n")
	b.WriteString("// generatedLtNgTraps are the " + trapModule + " notifications under " + trapParent + ", by\n// notification number (the numbers mbgLtNgListOfPendingAlarms reports).\n")
	b.WriteString("var generatedLtNgTraps = map[int]MIBTrap{\n")
	for _, t := range traps {
		fmt.Fprintf(&b, "\t%d: {Name: %q, Description: %s},\n", t.Number, t.Name, strconv.Quote(t.Description))
	}
	b.WriteString("}\n")
	return format.Source(b.Bytes())
}
