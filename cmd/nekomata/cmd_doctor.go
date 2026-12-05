package main

import (
	"flag"
	"fmt"
	"os"

	"nekomata/api"
	"nekomata/internal/obs"
)

func runDoctor(args []string) {
	fail := false
	report := func(c obs.DoctorCheck) {
		fmt.Printf("%s: %s %s\n", c.Name, c.Status, c.Detail)
		if c.Status == "fail" {
			fail = true
		}
	}
	for _, c := range obs.Doctor() {
		report(c)
	}
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	androidDir := fs.String("android", "", "run Android packaging preflight on DIR (e.g. nekomata/android)")
	_ = fs.Parse(args)
	if *androidDir != "" {
		for _, c := range obs.AndroidDoctor(*androidDir, api.BinVersion) {
			report(c)
		}
	}
	if fail {
		os.Exit(2)
	}
}
