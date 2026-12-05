package main

import (
	"fmt"
	"os"
	"strings"

	"nekomata/api"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: nekomata <init|serve|chat|exec|pair|relay|doctor|export|import|workspace|thread|version> ...")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "init":
		runInit(os.Args[2:])
	case "serve":
		runServe(os.Args[2:])
	case "chat":
		runChat(os.Args[2:])
	case "exec":
		runExec(os.Args[2:])
	case "pair":
		runPair(os.Args[2:])
	case "relay":
		runRelay(os.Args[2:])
	case "doctor":
		runDoctor(os.Args[2:])
	case "export":
		runExport(os.Args[2:])
	case "import":
		runImport(os.Args[2:])
	case "workspace":
		runWorkspace(os.Args[2:])
	case "thread":
		runThread(os.Args[2:])
	case "sandbox-exec":
		fmt.Println("sandbox-exec is internal (re-exec by serve only); refusing direct use")
		os.Exit(2)
	case "version":
		fmt.Println("nekomata " + api.BinVersion + " " + api.Protocol)
	default:
		fmt.Println("unknown command:", os.Args[1])
		os.Exit(2)
	}
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }
