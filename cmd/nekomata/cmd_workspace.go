package main

import (
	"flag"
	"fmt"
	"os"
)

func runWorkspace(args []string) {
	if len(args) == 0 {
		fmt.Println("usage: nekomata workspace <list|create|add|remove> [--project .] ...")
		os.Exit(2)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		fs := flag.NewFlagSet("workspace list", flag.ExitOnError)
		project := fs.String("project", ".", "main project directory")
		_ = fs.Parse(rest)
		b, err := buildCore(*project)
		if err != nil {
			fmt.Fprintln(os.Stderr, "workspace list:", err)
			os.Exit(1)
		}
		defer b.St.Close()
		list, err := b.Svc.WorkspaceList()
		if err != nil {
			fmt.Fprintln(os.Stderr, "workspace list:", err)
			os.Exit(1)
		}
		for _, w := range list {
			fmt.Printf("%s\t%s\ttrusted=%v\n", w["id"], w["path"], w["trusted"])
		}
	case "create":
		fs := flag.NewFlagSet("workspace create", flag.ExitOnError)
		project := fs.String("project", ".", "main project directory")
		branch := fs.String("branch", "", "git branch to checkout/create (empty = detached HEAD)")
		base := fs.String("base", "", "base commit for the worktree (default HEAD)")
		_ = fs.Parse(rest)
		if fs.NArg() == 0 {
			fmt.Fprintln(os.Stderr, "workspace create: name required")
			os.Exit(2)
		}
		b, err := buildCore(*project)
		if err != nil {
			fmt.Fprintln(os.Stderr, "workspace create:", err)
			os.Exit(1)
		}
		defer b.St.Close()
		w, err := b.Svc.WorkspaceCreate(fs.Arg(0), *branch, *base)
		if err != nil {
			fmt.Fprintln(os.Stderr, "workspace create:", err)
			os.Exit(1)
		}
		fmt.Printf("created %s\t%s\n", w["id"], w["path"])
	case "add":
		fs := flag.NewFlagSet("workspace add", flag.ExitOnError)
		project := fs.String("project", ".", "main project directory")
		name := fs.String("name", "", "workspace display name (default: directory base)")
		path := fs.String("path", "", "existing directory to add")
		_ = fs.Parse(rest)
		if *path == "" && fs.NArg() > 0 {
			*path = fs.Arg(0)
		}
		if *path == "" {
			fmt.Fprintln(os.Stderr, "workspace add: --path (or a positional directory) required")
			os.Exit(2)
		}
		b, err := buildCore(*project)
		if err != nil {
			fmt.Fprintln(os.Stderr, "workspace add:", err)
			os.Exit(1)
		}
		defer b.St.Close()
		w, err := b.Svc.WorkspaceAdd(*name, *path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "workspace add:", err)
			os.Exit(1)
		}
		fmt.Printf("added %s\t%s\n", w["id"], w["path"])
	case "remove":
		fs := flag.NewFlagSet("workspace remove", flag.ExitOnError)
		project := fs.String("project", ".", "main project directory")
		force := fs.Bool("force", false, "discard uncommitted changes and threads")
		_ = fs.Parse(rest)
		if fs.NArg() == 0 {
			fmt.Fprintln(os.Stderr, "workspace remove: id required")
			os.Exit(2)
		}
		b, err := buildCore(*project)
		if err != nil {
			fmt.Fprintln(os.Stderr, "workspace remove:", err)
			os.Exit(1)
		}
		defer b.St.Close()
		if err := b.Svc.WorkspaceRemove(fs.Arg(0), *force); err != nil {
			fmt.Fprintln(os.Stderr, "workspace remove:", err)
			os.Exit(1)
		}
		fmt.Println("removed", fs.Arg(0))
	default:
		fmt.Println("unknown workspace subcommand:", sub)
		os.Exit(2)
	}
}
