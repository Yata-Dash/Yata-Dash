// defbundle builds and signs the file that brings the definitions in this
// checkout to Yatas already installed (see internal/defbundle). The
// definitions workflow runs it:
//
//	go run ./tools/defbundle -out definitions-v1.json [-previous <the published one>]
//
// It reads the commit, not the working tree, and the history before it, so it
// needs a full clone. The private key comes from YATA_DEFINITIONS_KEY (several,
// separated by spaces, sign it with each). With nothing new to publish it
// writes nothing.
//
//	go run ./tools/defbundle -newkey <file>
//
// makes a key pair: the private half goes into the file, for the secret of that
// name, and the public half is printed, for internal/defbundle's trusted list.
package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defbundle"
	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

const keyVar = "YATA_DEFINITIONS_KEY"

// published are the parts of defs/ that Yata reads. The templates are for
// people writing a definition.
var published = []string{"defs/trackers", "defs/types", "defs/pathways", "defs/optout.json"}

func main() {
	log.SetFlags(0)
	log.SetPrefix("defbundle: ")
	out := flag.String("out", "", "file to write")
	previous := flag.String("previous", "", "the file published now, if there is one")
	newKey := flag.String("newkey", "", "make a key pair, with the private half in this file")
	flag.Parse()
	switch {
	case *newKey != "":
		pub, err := makeKey(*newKey)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("public key:", pub)
	case *out != "":
		said, err := run(".", *out, *previous, os.Getenv(keyVar), defbundle.Trusted(), time.Now())
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(said)
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func makeKey(path string) (public string, err error) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", err
	}
	// Never over an existing file: it may be the only copy of the key in use.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		f.Close()
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pub), f.Close()
}

func readKeys(s string) ([]ed25519.PrivateKey, error) {
	var keys []ed25519.PrivateKey
	for _, k := range strings.Fields(s) {
		seed, err := base64.StdEncoding.DecodeString(k)
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New(keyVar + " doesn't hold a key made with -newkey") // never the value
		}
		keys = append(keys, ed25519.NewKeyFromSeed(seed))
	}
	if len(keys) == 0 {
		return nil, errors.New(keyVar + " is empty")
	}
	return keys, nil
}

// run publishes the commit checked out in repo as the file out, unless that
// would be the same as the previous one.
func run(repo, out, previous, keys string, trusted []ed25519.PublicKey, now time.Time) (string, error) {
	signWith, err := readKeys(keys)
	if err != nil {
		return "", err
	}
	b, err := build(repo)
	if err != nil {
		return "", err
	}
	b.Published = now.UTC().Truncate(time.Second)
	if err := defs.Check(b); err != nil {
		return "", fmt.Errorf("not published: %w", err)
	}
	// Yata would keep the pathways data it has, but say it was updated.
	if _, err := pathways.Parse([]byte(b.Files["pathways/routes.json"])); err != nil {
		return "", fmt.Errorf("not published: pathways/routes.json: %w", err)
	}
	old, oldFile, err := readPrevious(previous, trusted)
	if err != nil {
		return "", err
	}
	if old != nil {
		// With a key added, the same definitions are published again: the next
		// Yata may trust only that one.
		if b.App == old.App && reflect.DeepEqual(b.Files, old.Files) && reflect.DeepEqual(b.Older, old.Older) && signedByAll(oldFile, signWith) {
			return "nothing new since " + old.Commit, nil
		}
		if path := missing(old, b); path != "" {
			return "", fmt.Errorf("not published: people would go back to an older %s: the one published now, of %s, isn't part of %s", path, old.Commit, b.Commit)
		}
	}
	file, err := defbundle.Seal(*b, signWith...)
	if err != nil {
		return "", err
	}
	if len(file) > defbundle.MaxSize {
		return "", fmt.Errorf("not published: %d bytes is more than a Yata reads", len(file))
	}
	if _, err := defbundle.Open(file, trusted); err != nil {
		return "", fmt.Errorf("not published: a Yata would refuse the file: %w", err)
	}
	if err := os.WriteFile(out, file, 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d files of %s, %d bytes", len(b.Files), b.Commit, len(file)), nil
}

// missing names a file published now that is neither in b nor in its history;
// "" if there is none. Commits can't tell: a release's merge commit on main
// never becomes part of dev.
func missing(old, b *defbundle.Bundle) string {
	for _, path := range slices.Sorted(maps.Keys(old.Files)) {
		id := defbundle.ID([]byte(old.Files[path]))
		if now, there := b.Files[path]; there && defbundle.ID([]byte(now)) == id || slices.Contains(b.Older[path], id) {
			continue
		}
		return path
	}
	return ""
}

func signedByAll(file []byte, keys []ed25519.PrivateKey) bool {
	for _, k := range keys {
		if _, err := defbundle.Open(file, []ed25519.PublicKey{k.Public().(ed25519.PublicKey)}); err != nil {
			return false
		}
	}
	return true
}

// readPrevious opens the file published now. One this source's keys don't fit
// is an error: it may be newer.
func readPrevious(path string, trusted []ed25519.PublicKey) (*defbundle.Bundle, []byte, error) {
	if path == "" {
		return nil, nil, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	b, err := defbundle.Open(raw, trusted)
	if err != nil {
		return nil, nil, fmt.Errorf("the file published now can't be opened: %w", err)
	}
	return b, raw, nil
}

// build reads the definitions of repo's commit, and which versions of them came
// before it.
func build(repo string) (*defbundle.Bundle, error) {
	if s, err := git(repo, "rev-parse", "--is-shallow-repository"); err != nil {
		return nil, err
	} else if strings.TrimSpace(string(s)) != "false" {
		return nil, errors.New("this clone has no history: fetch all of it")
	}
	head, err := git(repo, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	b := &defbundle.Bundle{
		App: version.Version, Commit: strings.TrimSpace(string(head)),
		Files: map[string]string{}, Older: map[string][]string{},
	}

	// <mode> blob <id>\t<path>
	tree, err := git(repo, append([]string{"ls-tree", "-r", "HEAD", "--"}, published...)...)
	if err != nil {
		return nil, err
	}
	for line := range lines(tree) {
		meta, path, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if len(fields) != 3 || !strings.HasSuffix(path, ".json") {
			continue
		}
		body, err := git(repo, "cat-file", "blob", fields[2])
		if err != nil {
			return nil, err
		}
		b.Files[strings.TrimPrefix(path, "defs/")] = string(body)
	}

	// :<old mode> <new mode> <old id> <new id> <status>\t<path>, for every commit
	// and, for a merge, against each parent.
	history, err := git(repo, append([]string{"log", "-m", "--format=", "--raw", "--no-abbrev", "--no-renames", "HEAD", "--"}, published...)...)
	if err != nil {
		return nil, err
	}
	for line := range lines(history) {
		meta, path, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if len(fields) != 5 || !strings.HasSuffix(path, ".json") {
			continue
		}
		path = strings.TrimPrefix(path, "defs/")
		for _, id := range fields[2:4] {
			current, there := b.Files[path]
			if strings.Trim(id, "0") == "" || there && id == defbundle.ID([]byte(current)) || slices.Contains(b.Older[path], id) {
				continue
			}
			b.Older[path] = append(b.Older[path], id)
		}
	}
	for _, ids := range b.Older {
		slices.Sort(ids)
	}
	return b, nil
}

func lines(out []byte) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		s := bufio.NewScanner(bytes.NewReader(out))
		for s.Scan() {
			if !yield(s.Text()) {
				return
			}
		}
	}
}

func git(repo string, args ...string) ([]byte, error) {
	// Paths as they are: git quotes unusual ones otherwise.
	cmd := exec.Command("git", append([]string{"-C", repo, "-c", "core.quotePath=false"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
