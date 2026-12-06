package components

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// statusTarget is where an element sends an error response, e.g. hx-status:4xx="target:#toaster swap:beforeend" in a
// template or "hx-status:5xx": "..." in its attributes
var statusTarget = regexp.MustCompile(`hx-status:([45]xx)"?\s*[=:]\s*"([^"]*)"`)

// TestErrorsGoToTheToaster checks every element sending a 4xx to #toaster also sends a 5xx there, as one without would
// swap a server error's toast into its own target, and that both add to the toasts shown rather than replace them
func TestErrorsGoToTheToaster(t *testing.T) {
	const toaster = "target:#toaster swap:beforeend"
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".templ" {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		counts := map[string]int{}
		for _, match := range statusTarget.FindAllStringSubmatch(string(source), -1) {
			if strings.Contains(match[2], "#toaster") && match[2] != toaster {
				t.Errorf("%s sends a %s to %q, not %q", path, match[1], match[2], toaster)
			}
			counts[match[1]+" "+match[2]]++
		}
		if counts["4xx "+toaster] != counts["5xx "+toaster] {
			t.Errorf("%s sends %d 4xx but %d 5xx to the toaster", path, counts["4xx "+toaster], counts["5xx "+toaster])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// attributesWith are the templ.Attributes{...} literals of a template's source that have the attribute named, each to
// its closing brace, with the braces inside its strings not counted
func attributesWith(source, name string) []string {
	var found []string
	const open = "templ.Attributes{"
	for start := strings.Index(source, open); start >= 0; {
		end, depth, quote := start+len(open), 1, byte(0)
		for ; end < len(source) && depth > 0; end++ {
			switch c := source[end]; {
			case quote != 0 && c == '\\' && quote == '"':
				end++
			case quote != 0:
				if c == quote {
					quote = 0
				}
			case c == '"' || c == '`':
				quote = c
			case c == '{':
				depth++
			case c == '}':
				depth--
			}
		}
		if literal := source[start:end]; strings.Contains(literal, `"`+name+`"`) {
			found = append(found, literal)
		}
		next := strings.Index(source[start+len(open):], open)
		if next < 0 {
			break
		}
		start += len(open) + next
	}
	return found
}

// TestDeletesSendErrorsToTheToaster checks every element that deletes sends its 4xx and 5xx to #toaster itself. htmx
// reads hx-status from the element that sent the request only, not from its form, so one without swaps the error into
// its own target, as over the card or the form the button is in
func TestDeletesSendErrorsToTheToaster(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".templ" {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(source), "hx-delete=") {
			t.Errorf("%s has an hx-delete outside templ.Attributes, which this test does not read", path)
		}
		for _, attributes := range attributesWith(string(source), "hx-delete") {
			for _, status := range []string{"4xx", "5xx"} {
				if !strings.Contains(attributes, `"hx-status:`+status+`"`) {
					t.Errorf("%s: a delete does not say where a %s goes: %s", path, status, attributes)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
