// Command usergen learns how usernames are built from example lists and uses
// that knowledge to edit usernames you give it into new ones. What it learns
// is saved to a model file, and every training run adds to the existing model
// instead of starting over. Both scale to millions of usernames.
//
// Run it without arguments for an interactive menu, or use the subcommands
// below from scripts.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"

	"github.com/anaassss/Project/markov"
)

const (
	defaultModel = "usergen.model"
	legacyModel  = "usergen.json" // the default before models became binary
	defaultOrder = 3
)

const usage = `usergen learns how usernames are built and edits usernames into new ones.

Usage:
  usergen                            interactive menu with every feature and its settings
  usergen train    [flags] FILE...   learn from username lists (one per line, "-" for stdin)
  usergen edit     [flags] FILE      edit each username in FILE; saves edited_<count>.txt
  usergen stats    [flags]           show what the saved model has learned
  usergen history  import|stats|clear  usernames given before, never given again

Garbage usernames (emails, IDs, keyboard mashes, placeholders like [deleted],
and so on) are never learned and never made.

Run "usergen <command> -h" for a command's flags.
`

func main() {
	if len(os.Args) < 2 {
		if err := menu(os.Stdin, os.Stdout, settingsFile); err != nil {
			fmt.Fprintln(os.Stderr, "usergen:", err)
			os.Exit(1)
		}
		return
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "train":
		err = train(args)
	case "edit":
		err = editCommand(args)
	case "stats":
		err = stats(args)
	case "history":
		err = historyCommand(args)
	case "-h", "-help", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "usergen:", err)
		os.Exit(1)
	}
}

// errNoModel reports that nothing has been learned yet.
var errNoModel = errors.New("nothing learned yet")

// loadModel loads the model at path, returning an error wrapping errNoModel
// if it does not exist. A model saved under the old default name is used if
// the default one does not exist yet.
func loadModel(path string) (*markov.Model, error) {
	m, err := markov.Load(path)
	if errors.Is(err, fs.ErrNotExist) && path == defaultModel {
		m, err = markov.Load(legacyModel)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: no model at %s; train on a file of usernames first", errNoModel, path)
	}
	return m, err
}

// loadOrCreate loads the model at path, or returns a new one of the given
// order and true if none exists.
func loadOrCreate(path string, order int) (*markov.Model, bool, error) {
	m, err := loadModel(path)
	if errors.Is(err, errNoModel) {
		m, err = markov.New(order)
		return m, true, err
	}
	return m, false, err
}

func stats(args []string) error {
	flags := flag.NewFlagSet("stats", flag.ExitOnError)
	modelPath := flags.String("model", defaultModel, "model file to inspect")
	flags.Parse(args)

	m, err := loadModel(*modelPath)
	if err != nil {
		return err
	}
	describeModel(os.Stdout, *modelPath, m)
	return nil
}

// orRandom returns seed, or a random one if seed is 0.
func orRandom(seed uint64) uint64 {
	if seed == 0 {
		return rand.Uint64()
	}
	return seed
}
