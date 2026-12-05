package main

import (
	"flag"
	"fmt"
	"os"
)

func runThread(args []string) {
	if len(args) == 0 {
		fmt.Println("usage: nekomata thread <move|rename> ...")
		os.Exit(2)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "move":
		fs := flag.NewFlagSet("thread move", flag.ExitOnError)
		project := fs.String("project", ".", "main project directory")
		threadID := fs.String("thread", "", "thread id")
		workspace := fs.String("workspace", "", "target workspace id")
		_ = fs.Parse(rest)
		if *threadID == "" || *workspace == "" {
			fmt.Fprintln(os.Stderr, "thread move: --thread and --workspace required")
			os.Exit(2)
		}
		b, err := buildCore(*project)
		if err != nil {
			fmt.Fprintln(os.Stderr, "thread move:", err)
			os.Exit(1)
		}
		defer b.St.Close()
		th, err := b.Svc.ThreadMove(*threadID, *workspace)
		if err != nil {
			fmt.Fprintln(os.Stderr, "thread move:", err)
			os.Exit(1)
		}
		fmt.Printf("moved thread %s -> workspace %s\n", th.ID, th.ProjectID)
	case "rename":
		fs := flag.NewFlagSet("thread rename", flag.ExitOnError)
		project := fs.String("project", ".", "main project directory")
		threadID := fs.String("thread", "", "thread id")
		_ = fs.Parse(rest)
		if *threadID == "" || fs.NArg() == 0 {
			fmt.Fprintln(os.Stderr, "thread rename: --thread and title required")
			os.Exit(2)
		}
		b, err := buildCore(*project)
		if err != nil {
			fmt.Fprintln(os.Stderr, "thread rename:", err)
			os.Exit(1)
		}
		defer b.St.Close()
		if err := b.Svc.UpdateThreadTitle(*threadID, fs.Arg(0)); err != nil {
			fmt.Fprintln(os.Stderr, "thread rename:", err)
			os.Exit(1)
		}
		fmt.Println("renamed", *threadID)
	default:
		fmt.Println("unknown thread subcommand:", sub)
		os.Exit(2)
	}
}
