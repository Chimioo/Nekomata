package main

import (
	"flag"
	"fmt"
	"os"

	"nekomata/internal/gateway"
)

func runPair(args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	_ = fs.String("expires", "5m", "pair code lifetime")
	var addrs multiFlag
	fs.Var(&addrs, "addr", "advertised address (repeatable)")
	_ = fs.Parse(args)
	pm, err := gateway.NewPairManager("nekomata-core")
	if err != nil {
		fmt.Fprintln(os.Stderr, "pair init:", err)
		os.Exit(1)
	}
	a := []string(addrs)
	if len(a) == 0 {
		a = []string{"127.0.0.1:7788"}
	}
	qr, err := pm.Mint(a)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pair mint:", err)
		os.Exit(1)
	}
	fmt.Println(gateway.QRJSON(qr))
}
