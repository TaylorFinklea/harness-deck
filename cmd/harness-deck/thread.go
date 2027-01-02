package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TaylorFinklea/harness-deck/internal/config"
	"github.com/TaylorFinklea/harness-deck/internal/thread"
	"github.com/TaylorFinklea/harness-deck/internal/threadgate"
)

const threadUsage = `usage:
  hdeck thread [--default-browser]   open Thread on this computer
  hdeck thread add --name NAME --checkout FOLDER [--checkout FOLDER ...] [--deck-reports NAME ...] [--conversation ID|FILE]
                                     choose what it reads. The conversation is one Codex session of
                                     the lead, which runs in the first folder
  hdeck thread list                  show what was added
  hdeck thread remove NAME | --all   stop reading it, and delete what was kept

Thread is off until config.json has "thread": {"enabled": true}.`

func cmdThread(args []string) {
	cfg, err := config.Load()
	if err != nil {
		fatal("config", err)
	}
	app := &thread.App{Dir: cfg.ThreadDir(), CentralDir: config.Expand(cfg.CentralDir)}
	verb := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "":
		err = threadOpen(cfg, args)
	case "add": // while it is off, only looking and removing work
		info, statErr := os.Stdin.Stat()
		if err = threadOff(cfg); err == nil {
			err = threadAdd(app, args, os.Stdin, statErr == nil && info.Mode()&os.ModeCharDevice != 0, os.Stdout)
		}
	case "list":
		err = threadList(app, os.Stdout)
	case "remove":
		err = threadRemove(app, args, os.Stdout)
	default:
		err = flag.ErrHelp
	}
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, threadUsage)
		os.Exit(2)
	}
	if err != nil {
		fatal("thread", err)
	}
}

func threadFlags() *flag.FlagSet {
	fs := flag.NewFlagSet("thread", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func threadOff(cfg config.Config) error {
	if cfg.Thread.Enabled {
		return nil
	}
	return fmt.Errorf("Thread is off. To turn it on, put \"thread\": {\"enabled\": true} into %s and restart Harness Deck", config.Path())
}

// threadOpen asks the running dashboard for a page that opens once. Only the name of
// that private file is passed on, and never what is in it.
func threadOpen(cfg config.Config, args []string) error {
	fs := threadFlags()
	useDefault := fs.Bool("default-browser", false, "")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		return flag.ErrHelp
	}
	if err := threadOff(cfg); err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	file, err := threadgate.Ask(ctx, cfg.ThreadDir())
	if errors.Is(err, threadgate.ErrClosed) {
		return errors.New("Thread is not running. Start Harness Deck, or restart it if you turned Thread on since: brew services restart harness-deck")
	}
	if err != nil {
		return err
	}
	if err := openWindow((&url.URL{Scheme: "file", Path: file}).String(), *useDefault); err != nil {
		return err
	}
	fmt.Println("Opened Thread.")
	return nil
}

var plainArgument = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

type folders []string

func (f *folders) String() string     { return strings.Join(*f, ", ") }
func (f *folders) Set(s string) error { *f = append(*f, s); return nil }

// threadAdd shows exactly what will be read and kept, and saves nothing without a yes
// that someone typed.
func threadAdd(app *thread.App, args []string, in io.Reader, terminal bool, out io.Writer) error {
	fs := threadFlags()
	var e thread.Enrollment
	var dirs, deck folders
	fs.StringVar(&e.Name, "name", "", "")
	fs.StringVar(&e.Conversation, "conversation", "", "")
	fs.Var(&dirs, "checkout", "")
	fs.Var(&deck, "deck-reports", "")
	if fs.Parse(args) != nil || fs.NArg() > 0 || e.Name == "" || len(dirs) == 0 {
		return flag.ErrHelp
	}
	for _, dir := range dirs {
		path, err := realPath(dir)
		if err != nil {
			return err
		}
		e.Checkouts = append(e.Checkouts, path)
	}
	for _, name := range deck {
		folder, err := app.DeckFolder(name)
		if err != nil {
			return err
		}
		e.DeckReports = append(e.DeckReports, folder)
	}
	if len(deck) == 0 {
		for _, path := range e.Checkouts {
			name := filepath.Base(path)
			if folder, err := app.DeckFolder(name); err == nil {
				name = filepath.Base(folder.Path) // as Deck spells it
				arg := name
				if !plainArgument.MatchString(name) {
					arg = "'" + strings.ReplaceAll(name, "'", "'\\''") + "'"
				}
				fmt.Fprintf(out, "Deck also has a report folder named %q. To read it too, add --deck-reports %s.\n\n", name, arg)
			}
		}
	}
	if e.Conversation != "" {
		path, err := conversationFile(e.Conversation)
		if err != nil {
			return err
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return errors.New("there is no session file at " + path)
		}
		e.Conversation = path
	}
	if err := app.Check(e); err != nil {
		return err
	}
	leaves, agreed, err := app.Leaves(e)
	if err != nil {
		return err
	}
	e.Agreed = agreed
	fmt.Fprint(out, threadConsent(app.Dir, e, leaves))
	if !terminal {
		return errors.New("nothing was added. Run this yourself in a terminal, because it needs your answer")
	}
	ask := "Type yes to add it: "
	if len(leaves) > 0 {
		ask = "Type yes to replace it, and to delete that: "
	}
	fmt.Fprint(out, ask)
	line, _ := bufio.NewReader(io.LimitReader(in, 100)).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("nothing was added")
	}
	if err := os.MkdirAll(filepath.Dir(app.Dir), 0o700); err != nil {
		return err
	}
	if err := app.Add(e); err != nil {
		return err
	}
	fmt.Fprintf(out, "Added %s. Nothing was read yet. Open Thread with hdeck thread, and press Check now.\n", e.Name)
	return nil
}

func threadConsent(dir string, e thread.Enrollment, leaves []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nThread will read this, on this computer, each time you press Check now:\n", e.Name)
	for _, path := range e.Checkouts {
		fmt.Fprintf(&b, "  %s\n    its status board, the Deck reports saved in it with your answers, and the times of its commits\n", path)
	}
	for _, folder := range e.DeckReports {
		fmt.Fprintf(&b, `  %s
    Deck's own folder for reports that name their project “%[2]s”, with your answers.
    Every report in it is opened to see which project it names. Only those that name “%[2]s” are used.
    If another project uses this name too, its reports show up here as well.
`, folder.Path, filepath.Base(folder.Path))
	}
	if e.Conversation != "" {
		fmt.Fprintf(&b, "  %s\n    your messages and the final answers of the lead, from the last 7 days\n", e.Conversation)
	}
	fmt.Fprintf(&b, `
It keeps this in %s, which only your account can open:
  excerpts of the conversation, for 7 days after each message
  board and report entries, until 7 days after a check no longer finds them
  what you say in Thread, and the messages you copy, until 7 days after the item
  left your lists, or after you said it if that is later
After that only identifiers and dates stay, so that a closed item does not come back.
If you do not check for 8 weeks, all entries go. Harness Deck has to run for that.

Nothing goes to a model, to a session or to another computer.
hdeck thread remove %q stops this and deletes what was kept.

`, dir, e.Name)
	if len(leaves) > 0 {
		fmt.Fprintf(&b, "%s was added before, and this replaces it. Thread deletes what it kept from here, and what\nyou said about it:\n  %s\n\n", e.Name, strings.Join(leaves, "\n  "))
	}
	return b.String()
}

func threadList(app *thread.App, out io.Writer) error {
	list, err := app.Projects()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(out, "No project was added. Thread reads nothing.")
	}
	for _, e := range list {
		fmt.Fprintln(out, e.Name)
		for _, path := range e.Checkouts {
			fmt.Fprintln(out, "  "+path)
		}
		for _, folder := range e.DeckReports {
			fmt.Fprintln(out, "  "+folder.Path+" (Deck reports)")
		}
		if e.Conversation != "" {
			fmt.Fprintln(out, "  "+e.Conversation)
		}
	}
	return nil
}

func threadRemove(app *thread.App, args []string, out io.Writer) error {
	name := strings.Join(args, " ")
	if name == "" || strings.HasPrefix(name, "-") && name != "--all" {
		return flag.ErrHelp
	}
	if name == "--all" {
		if err := app.Remove(""); err != nil {
			return err
		}
		fmt.Fprintln(out, "Thread reads nothing now. All that it kept is deleted.")
		return nil
	}
	if err := app.Remove(name); err != nil {
		return err
	}
	fmt.Fprintf(out, "Thread no longer reads %s. What it kept about it is deleted.\n", name)
	return nil
}

func realPath(path string) (string, error) {
	path, err := filepath.Abs(config.Expand(path))
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%s does not exist", path)
	}
	return spelled(real), nil
}

// spelled gives a path the letters that its folders have on the disk. A Mac opens
// “Garden” for “garden”, but a report and a session name the folder as it is.
func spelled(path string) string {
	above, name := filepath.Dir(path), filepath.Base(path)
	if above == path {
		return path
	}
	above = spelled(above)
	list, _ := os.ReadDir(above) // if it cannot be listed, the path stays as it was typed
	if !slices.ContainsFunc(list, func(e os.DirEntry) bool { return e.Name() == name }) {
		want, err := os.Lstat(path)
		for _, e := range list {
			if got, bad := os.Lstat(filepath.Join(above, e.Name())); err == nil && bad == nil && strings.EqualFold(e.Name(), name) && os.SameFile(want, got) {
				name = e.Name()
			}
		}
	}
	return filepath.Join(above, name)
}

var sessionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// conversationFile finds the file of a Codex session by its id.
func conversationFile(s string) (string, error) {
	if !sessionID.MatchString(s) {
		return filepath.Abs(config.Expand(s))
	}
	list, err := filepath.Glob(config.Expand("~/.codex/sessions/*/*/*/rollout-*-" + s + ".jsonl"))
	if err != nil || len(list) != 1 {
		return "", errors.New("there is no single Codex session file with this id under ~/.codex/sessions")
	}
	return list[0], nil
}
