package main

import (
	"context"
	"fmt"
	"os"

	"nekomata/api"
	"nekomata/internal/agent"
	"nekomata/internal/ctxeng"
	"nekomata/internal/gateway"
	"nekomata/internal/obs"
	"nekomata/internal/provider"
	"nekomata/internal/store"
	"nekomata/internal/tool"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: nekomata <serve|chat|exec|pair|doctor|sandbox-exec> ...")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "exec":
		runExec()
	case "doctor":
		runDoctor()
	case "serve":
		runServe()
	case "pair":
		runPair()
	case "relay":
		fmt.Println("relay bearer: M2 wires dial-out WS; opaque router ready in internal/relay")
	case "chat":
		fmt.Println("chat TUI speaks NMP only (M2 wires it to serve); use exec for now")
	case "sandbox-exec":
		fmt.Println("sandbox-exec is internal (re-exec by serve only); refusing direct use")
		os.Exit(2)
	default:
		fmt.Println("unknown command:", os.Args[1])
		os.Exit(2)
	}
}

func buildCore(message string) (api.CoreService, store.Store) {
	st, err := store.OpenMemory()
	if err != nil {
		fmt.Println("store open:", err)
		os.Exit(1)
	}
	ctx := context.Background()
	_ = st.CreateProject(ctx, "default", "default", ".")
	eng := ctxeng.New(st)
	hub := &provider.FakeHub{P: &provider.FakeProvider{Text: message}}
	tools := tool.NewStatic(nil, nil)
	rt := agent.New(st, eng, hub, tools)
	return &agent.Service{R: rt}, st
}

func runExec() {
	var project, message string
	for i := 2; i < len(os.Args); i++ {
		if os.Args[i] == "--project" && i+1 < len(os.Args) {
			project = os.Args[i+1]
			i++
		} else if os.Args[i] == "--message" && i+1 < len(os.Args) {
			message = os.Args[i+1]
			i++
		}
	}
	if project == "" {
		project = "default"
	}
	if message == "" {
		message = "hello"
	}
	svc, st := buildCore("echo: " + message)
	defer st.Close()
	th, err := svc.CreateThread(project, "exec")
	if err != nil {
		fmt.Println("create thread:", err)
		os.Exit(1)
	}
	turnID, err := svc.StartTurn(th.ID, message, "fake", "fake-1")
	if err != nil {
		fmt.Println("start turn:", err)
		os.Exit(1)
	}
	_, items, _ := svc.ReadThread(th.ID, 0, 200)
	fmt.Printf("turn=%s items=%d\n", turnID, len(items))
	for _, it := range items {
		fmt.Printf("- seq=%d kind=%s payload=%v\n", it.Seq, it.Kind, it.Payload)
	}
}

func runDoctor() {
	for _, c := range obs.Doctor() {
		fmt.Printf("%s: %s %s\n", c.Name, c.Status, c.Detail)
	}
}

func runServe() {
	// M1: inproc demo of the gateway dispatch path (UDS/WS land in M2).
	svc, st := buildCore("served")
	defer st.Close()
	gw := gateway.New(svc)
	ctx := context.Background()
	res, rpcErr := gw.Dispatch(ctx, "local", api.Request{JSONRPC: "2.0", ID: "1", Method: "initialize"})
	if rpcErr != nil {
		fmt.Println("serve init:", rpcErr.Message)
		os.Exit(1)
	}
	init := res.(api.InitializeResult)
	fmt.Printf("serve ok: protocol=%s limits=%+v\n", init.Protocol, init.Limits)
}

func runPair() {
	pm, err := gateway.NewPairManager("nekomata-core")
	if err != nil { fmt.Println("pair init:", err); os.Exit(1) }
	addrs := []string{"127.0.0.1:7788"}
	for i := 2; i+1 < len(os.Args); i++ { if os.Args[i] == "--addr" { addrs = append(addrs, os.Args[i+1]); i++ } }
	qr, err := pm.Mint(addrs)
	if err != nil { fmt.Println("pair mint:", err); os.Exit(1) }
	fmt.Println(gateway.QRJSON(qr))
}
