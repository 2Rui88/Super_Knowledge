package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"superknowledge/config"
	"superknowledge/internal/bootstrap"
	"superknowledge/internal/kb"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := execute(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func execute(ctx context.Context, args []string) error {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	if command == "help" || command == "-h" {
		fmt.Println("super-knowledge [serve | seed -dir testdata/knowledge | search -query text [-mode hybrid] [-libraries finance]] [-config file]")
		return nil
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	settingsPath := flags.String("config", "", "application YAML configuration override")
	var path, query, mode, libraryList string
	switch command {
	case "serve":
	case "seed":
		flags.StringVar(&path, "dir", "testdata/knowledge", "directory with manifest.json and Markdown, Excel, or Word documents")
	case "search":
		flags.StringVar(&query, "query", "", "knowledge search query")
		flags.StringVar(&mode, "mode", "hybrid", "hybrid, semantic, or keyword")
		flags.StringVar(&libraryList, "libraries", "", "comma-separated subset of allowed libraries")
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected command arguments")
	}

	settings, err := config.Load(*settingsPath)
	if err != nil {
		return err
	}
	app, err := bootstrap.Open(ctx, settings)
	if err != nil {
		return err
	}
	defer app.Close()
	switch command {
	case "seed":
		result, err := app.Seed(ctx, path)
		if err != nil {
			return err
		}
		return printJSON(result)
	case "search":
		result, err := app.Search(ctx, kb.SearchArgs{Query: query, Mode: mode, LibraryIDs: config.SplitList(libraryList)})
		if err != nil {
			return err
		}
		return printJSON(result)
	default:
		return app.Serve(ctx)
	}
}

func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}
