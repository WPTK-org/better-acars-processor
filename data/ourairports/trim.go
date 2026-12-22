//go:build ignore

// Trim cuts OurAirports' airports.csv down to what the program embeds: open
// airports with an ICAO or IATA code, and only the columns it reads.
//
//	go run data/ourairports/trim.go airports.csv data/ourairports/airports.csv
package main

import (
	"cmp"
	"encoding/csv"
	"log"
	"os"
	"slices"
	"strconv"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: go run trim.go INPUT OUTPUT")
	}
	in, err := os.Open(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	rows, err := csv.NewReader(in).ReadAll()
	if err != nil {
		log.Fatal(err)
	}
	column := map[string]int{}
	for i, name := range rows[0] {
		column[name] = i
	}
	var out [][]string
	for _, row := range rows[1:] {
		get := func(name string) string {
			i, ok := column[name]
			if !ok {
				log.Fatalf("no column %q", name)
			}
			return row[i]
		}
		switch get("type") {
		case "large_airport", "medium_airport", "small_airport":
		default:
			continue
		}
		icao, iata := get("icao_code"), get("iata_code")
		if len(icao) != 4 {
			icao = ""
		}
		if len(iata) != 3 {
			iata = ""
		}
		if icao == "" && iata == "" {
			continue
		}
		// Four decimals is about 11 metres.
		short := func(s string) string {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				log.Fatalf("%s %s: %v", icao, iata, err)
			}
			return strconv.FormatFloat(f, 'f', 4, 64)
		}
		out = append(out, []string{icao, iata, get("type")[:1], get("name"), get("municipality"),
			get("iso_country"), short(get("latitude_deg")), short(get("longitude_deg"))})
	}
	// In a fixed order, so that an update shows only what changed.
	slices.SortFunc(out, func(a, b []string) int { return cmp.Or(slices.Compare(a[:2], b[:2]), cmp.Compare(a[3], b[3])) })
	f, err := os.Create(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	w := csv.NewWriter(f)
	if err := w.WriteAll(out); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}
