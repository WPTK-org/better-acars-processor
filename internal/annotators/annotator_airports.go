package annotators

import (
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/tidwall/words"
)

// More airports than this in one message is a list, not a route.
const maxAirports = 10

type AirportsAnnotator struct {
	// Name the airports whose four letter ICAO codes are in the message text, from a table built into the program. A code that is also an English word, such as WILL, or is spelled with A to F alone, only counts after a word such as DEST or ETA. Encoded or scrambled text can still give a wrong one.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Also take three letter IATA codes that follow a word such as DEST, ORIG or ETA. Guesses more, and is wrong more often.
	IATA bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a AirportsAnnotator) Info() core.ModuleInfo {
	return core.ModuleInfo{
		Block:    "Airports",
		Required: []string{"Enabled"},
		Fields:   []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
}

func (a AirportsAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a AirportsAnnotator) Configured() bool {
	return a.Enabled
}

func (a AirportsAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

// airportsFields lists the airports in the order the message names them.
type airportsFields struct {
	ICAO  string
	IATA  string
	Names string
}

func (a AirportsAnnotator) Samples() []any {
	return []any{airportsFields{}}
}

var (
	// Words after which a code is meant as an airport.
	airportContext = []string{"DEST", "DESTINATION", "ORIG", "ORIGIN", "DEP", "DEPARTURE", "ARR", "ARRIVAL",
		"ETA", "ALTN", "ALTERNATE", "APT", "AIRPORT", "DIVERT", "DIVERTING"}
	// Airport codes that in a message almost always mean something else and
	// are not English words.
	notAirports = []string{"DISP", "FWCS", "SATC"}
	// Three letter words that are also IATA codes.
	notIATA = []string{"AIR", "ALL", "AND", "ANY", "APU", "ARE", "BUT", "CAN", "DAY", "ETA", "FOR", "FUL", "GEN",
		"GET", "HAS", "MAY", "MIN", "NEW", "NOT", "NOW", "OFF", "OUR", "OUT", "PAX", "PER", "THE", "TIM", "USE", "WAS", "WILL", "YES", "YOU"}
)

type wordsKey struct{}

// englishCodes are the ICAO codes that are also English words.
func englishCodes(s *core.Store) map[string]bool {
	// Before keep, which must not be called from inside itself.
	table := airports(s)
	return core.Keep(s, wordsKey{}, func() map[string]bool {
		found := map[string]bool{}
		for _, word := range words.Words {
			if len(word) != 4 {
				continue
			}
			if code := strings.ToUpper(word); table.byICAO[code].ICAO != "" {
				found[code] = true
			}
		}
		return found
	})
}

// Characters that end a code. A hyphen does not: see airportTokens.
func airportDelimiter(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(",/:;.()=?!\"'", r)
}

// airportTokens splits text into what may be codes. A hyphen splits a route of
// ICAO codes such as KJFK-EGLL, and nothing else: C-FABC is a registration.
func airportTokens(table airportTable, text string) (tokens []string) {
	for _, token := range strings.FieldsFunc(text, airportDelimiter) {
		if parts := strings.Split(token, "-"); len(parts) > 1 &&
			!slices.ContainsFunc(parts, func(p string) bool { return table.byICAO[p].ICAO == "" }) {
			tokens = append(tokens, parts...)
			continue
		}
		tokens = append(tokens, token)
	}
	return tokens
}

// airportsIn finds the airports a message text names.
func airportsIn(s *core.Store, text string, iata bool) (found []airport) {
	table, english := airports(s), englishCodes(s)
	tokens := airportTokens(table, text)
	for i, token := range tokens {
		context := i > 0 && slices.Contains(airportContext, tokens[i-1])
		var a airport
		var ok bool
		switch {
		case len(token) == 4:
			a, ok = table.byICAO[token]
			// Letters from A to F alone are more often hex or cipher than a code.
			ok = ok && (context || !english[token] && !slices.Contains(notAirports, token) && strings.Trim(token, "ABCDEF") != "")
		case len(token) == 3 && iata && context:
			a, ok = table.byIATA[token]
			ok = ok && a.major && !slices.Contains(notIATA, token)
		}
		if ok && !slices.Contains(found, a) && len(found) < maxAirports {
			found = append(found, a)
		}
	}
	return found
}

func (a AirportsAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	found := airportsIn(s, core.GetAPMessageCommonFieldAsString(m, "MessageText"), a.IATA)
	if len(found) == 0 {
		return m, nil
	}
	var icao, iata, names []string
	for _, airport := range found {
		if airport.ICAO != "" {
			icao = append(icao, airport.ICAO)
		}
		if airport.IATA != "" {
			iata = append(iata, airport.IATA)
		}
		names = append(names, airport.Name)
	}
	return AddFields(m, airportsFields{
		ICAO: strings.Join(icao, ", "), IATA: strings.Join(iata, ", "), Names: strings.Join(names, "; "),
	}, a.Name(), a.SelectedFields), nil
}
