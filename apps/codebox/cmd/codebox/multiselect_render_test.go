package main

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

type multiSelectRenderCase struct {
	name    string
	newForm func(*testing.T) *huh.Form
	options []string
}

// newRenderTestForm builds a form with the same design production's huhRun
// attaches (#445), so the render regressions exercise the themed view the
// user sees rather than huh's stock theme.
func newRenderTestForm(groups ...*huh.Group) *huh.Form {
	return huh.NewForm(groups...).WithTheme(codeboxTheme{}).WithKeyMap(frenchKeyMap())
}

func multiSelectRenderCases() []multiSelectRenderCase {
	return []multiSelectRenderCase{
		{name: "setup platforms", newForm: captureSetupPlatformsForm, options: []string{"Albert API", "Mistral AI", "Compatible OpenAI"}},
		{name: "workspace apply detail", newForm: captureWorkspaceApplyDetailForm, options: []string{"README.md", "cmd/main.go"}},
	}
}

func TestMultiSelectFormsKeepOptionsVisibleOnShortTerminals(t *testing.T) {
	for _, tc := range multiSelectRenderCases() {
		t.Run(tc.name, func(t *testing.T) {
			for _, height := range []int{8, 12, 24, 40} {
				form := tc.newForm(t)
				form.Init()
				_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: height})
				view := ansi.Strip(form.View())
				for _, option := range tc.options {
					if !strings.Contains(view, option) {
						t.Errorf("terminal height %d hides option %q:\n%s", height, option, view)
					}
				}
				if !multiSelectCursorOnOption(view, tc.options[0]) {
					t.Errorf("terminal height %d hides the option cursor:\n%s", height, view)
				}
			}
		})
	}
}

func TestMultiSelectCursorSelectionScrollingAndResize(t *testing.T) {
	options := make([]huh.Option[string], 12)
	for i := range options {
		label := fmt.Sprintf("mcp-%02d", i)
		options[i] = huh.NewOption(label, label)
	}
	selected := []string{}
	form := newRenderTestForm(huh.NewGroup(newResizeTestMultiSelect(options, &selected, "MCP (facultatif)")))
	form.Init()
	_, _ = form.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	for range len(options) - 1 {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	}
	view := ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "mcp-11") {
		t.Fatalf("scrolling did not keep the last option and cursor visible:\n%s", view)
	}
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeySpace, Text: " "}))
	view = ansi.Strip(form.View())
	if !multiSelectSelectionOnOption(view, "mcp-11") {
		t.Fatalf("space did not toggle the visible option:\n%s", view)
	}

	_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	view = ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "mcp-11") || !multiSelectSelectionOnOption(view, "mcp-11") {
		t.Fatalf("growing the terminal lost the cursor or selection:\n%s", view)
	}
	_, _ = form.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	view = ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "mcp-11") || !multiSelectSelectionOnOption(view, "mcp-11") {
		t.Fatalf("shrinking the terminal lost the cursor or selection:\n%s", view)
	}
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: 'g', Text: "g"}))
	view = ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "mcp-00") {
		t.Fatalf("keyboard navigation back to the top failed:\n%s", view)
	}
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnd}))
	view = ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "mcp-11") {
		t.Fatalf("keyboard navigation to the bottom failed:\n%s", view)
	}
	_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	view = ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "mcp-11") {
		t.Fatalf("resize after End moved the cursor:\n%s", view)
	}
}

func TestMultiSelectShrinkPreservesNonFinalCursorAndSelection(t *testing.T) {
	options := make([]huh.Option[string], 12)
	for i := range options {
		label := fmt.Sprintf("mcp-%02d", i)
		options[i] = huh.NewOption(label, label)
	}
	selected := []string{}
	field := newResizeTestMultiSelect(options, &selected, "MCP (facultatif)").(*resizeCursorMultiSelect)
	form := newRenderTestForm(huh.NewGroup(field))
	form.Init()
	_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	for range 4 {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	}
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeySpace, Text: " "}))
	_, _ = form.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	view := ansi.Strip(form.View())
	hovered, ok := field.Hovered()
	if !ok || hovered != "mcp-04" {
		t.Fatalf("shrink moved the cursor to %q:\n%s", hovered, view)
	}
	if !multiSelectCursorOnOption(view, "mcp-04") || !multiSelectSelectionOnOption(view, "mcp-04") {
		t.Fatalf("shrink hid the cursor or its selection:\n%s", view)
	}
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeySpace, Text: " "}))
	if len(selected) != 0 {
		t.Fatalf("Space after shrink toggled %v instead of mcp-04", selected)
	}
}

func TestMultiSelectResizeIgnoresGreaterThanInOptionLabel(t *testing.T) {
	options := []huh.Option[string]{huh.NewOption("a>b.txt", "a>b.txt")}
	for i := 1; i < 12; i++ {
		label := fmt.Sprintf("file-%02d", i)
		options = append(options, huh.NewOption(label, label))
	}
	selected := []string{}
	field := newResizeTestMultiSelect(options, &selected, "MCP (facultatif)").(*resizeCursorMultiSelect)
	form := newRenderTestForm(huh.NewGroup(field))
	form.Init()
	_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	for range 11 {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	}
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeySpace, Text: " "}))
	_, _ = form.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	view := ansi.Strip(form.View())
	hovered, ok := field.Hovered()
	if !ok || hovered != "file-11" {
		t.Fatalf("filename containing > moved the cursor to %q:\n%s", hovered, view)
	}
	if !multiSelectCursorOnOption(view, "file-11") || !multiSelectSelectionOnOption(view, "file-11") {
		t.Fatalf("filename containing > hid the actual cursor:\n%s", view)
	}
}

func TestMultiSelectResizePreservesFirstVisibleRowAfterScrolling(t *testing.T) {
	options := make([]huh.Option[string], 12)
	for i := range options {
		label := fmt.Sprintf("mcp-%02d", i)
		options[i] = huh.NewOption(label, label)
	}
	selected := []string{}
	form := newRenderTestForm(huh.NewGroup(newResizeTestMultiSelect(options, &selected, "MCP (facultatif)")))
	form.Init()
	_, _ = form.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	for range 6 {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	}
	for range 2 {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyUp}))
	}
	_, _ = form.Update(tea.WindowSizeMsg{Width: 48, Height: 24})
	view := ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "mcp-04") {
		t.Fatalf("resize moved the first visible row after scrolling:\n%s", view)
	}
}

func TestMultiSelectResizePreservesActiveFilter(t *testing.T) {
	options := []huh.Option[string]{huh.NewOption("data.gouv.fr", "data-gouv"), huh.NewOption("chrome-devtools", "chrome-devtools")}
	selected := []string{}
	form := newRenderTestForm(huh.NewGroup(newResizeTestMultiSelect(options, &selected, "MCP (facultatif)")))
	form.Init()
	_, _ = form.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, key := range "/data" {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: key, Text: string(key), ShiftedCode: key}))
	}
	_, _ = form.Update(tea.WindowSizeMsg{Width: 80, Height: 23})
	view := ansi.Strip(form.View())
	if !strings.Contains(view, "/data") || strings.Contains(view, "/dataG") {
		t.Fatalf("resize changed the active filter:\n%s", view)
	}
	if !multiSelectCursorOnOption(view, "data.gouv.fr") {
		t.Fatalf("resize lost the filtered cursor:\n%s", view)
	}
}

func TestMultiSelectResizePreservesSecondDuplicateValue(t *testing.T) {
	options := []huh.Option[string]{huh.NewOption("first", "same"), huh.NewOption("second", "same"), huh.NewOption("third", "other")}
	selected := []string{}
	form := newRenderTestForm(huh.NewGroup(newResizeTestMultiSelect(options, &selected, "MCP (facultatif)")))
	form.Init()
	_, _ = form.Update(tea.WindowSizeMsg{Width: 80, Height: 6})
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	_, _ = form.Update(tea.WindowSizeMsg{Width: 80, Height: 7})
	view := ansi.Strip(form.View())
	if !multiSelectCursorOnOption(view, "second") {
		t.Fatalf("resize moved the cursor to the first duplicate value:\n%s", view)
	}
}

func TestMultiSelectResizeWithNoFilterMatchesDoesNotMoveCursor(t *testing.T) {
	options := []huh.Option[string]{huh.NewOption("data.gouv.fr", "data-gouv"), huh.NewOption("chrome-devtools", "chrome-devtools")}
	selected := []string{}
	form := newRenderTestForm(huh.NewGroup(newResizeTestMultiSelect(options, &selected, "MCP (facultatif)")))
	form.Init()
	_, _ = form.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, key := range "/zzz" {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: key, Text: string(key), ShiftedCode: key}))
	}
	_, _ = form.Update(tea.WindowSizeMsg{Width: 80, Height: 23})
	for _, key := range []rune{'\b', '\b', '\b', 'd', 'a', 't', 'a'} {
		_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: key, Text: string(key), ShiftedCode: key}))
	}
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeySpace, Text: " "}))
	if len(selected) != 1 || selected[0] != "data-gouv" {
		t.Fatalf("filter recovery after resize selected %v", selected)
	}
}

func TestMultiSelectFormsAccessibleModeKeepsOptions(t *testing.T) {
	for _, tc := range multiSelectRenderCases() {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			form := tc.newForm(t).WithAccessible(true).WithInput(strings.NewReader("0\n")).WithOutput(&output)
			if err := form.Run(); err != nil {
				t.Fatalf("accessible form: %v", err)
			}
			for _, option := range tc.options {
				if !strings.Contains(output.String(), option) {
					t.Errorf("accessible output hides %q:\n%s", option, output.String())
				}
			}
		})
	}
}

func multiSelectCursorOnOption(view, option string) bool {
	return multiSelectOptionLineContains(view, option, ">")
}

func multiSelectSelectionOnOption(view, option string) bool {
	return multiSelectOptionLineContains(view, option, "[x]")
}

func multiSelectOptionLineContains(view, option, marker string) bool {
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, option) && strings.Contains(line, marker) {
			return true
		}
	}
	return false
}

func captureSetupPlatformsForm(t *testing.T) *huh.Form {
	t.Helper()
	originalWizard, originalRun := wizardHuhFn, huhRun
	wizardHuhFn = func() bool { return true }
	var captured *huh.Form
	huhRun = func(form *huh.Form) error {
		captured = form
		return nil
	}
	defer func() { wizardHuhFn, huhRun = originalWizard, originalRun }()
	if _, err := chooseSetupPlatforms(nil, bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatalf("capture setup form: %v", err)
	}
	return captured
}

// newResizeTestMultiSelect builds a filterable multi-select with the same
// resize-safe cursor as the production wizard, for widget-level render tests.
func newResizeTestMultiSelect(options []huh.Option[string], value *[]string, title string) huh.Field {
	return keepMultiSelectCursorOnResize(huh.NewMultiSelect[string]().
		Title(title).
		Description("Espace ou x pour cocher/décocher ; Entrée pour valider la liste ; / pour filtrer.").
		Height(len(options) + 10).
		Filterable(true).
		Options(options...).
		Value(value))
}

func captureWorkspaceApplyDetailForm(t *testing.T) *huh.Form {
	t.Helper()
	originalRun := huhRun
	var captured *huh.Form
	huhRun = func(form *huh.Form) error {
		captured = form
		return nil
	}
	defer func() { huhRun = originalRun }()
	changes := []codebox.GuestChange{{Rel: "README.md"}, {Rel: "cmd/main.go"}}
	if _, err := workspaceApplyDetailFn(changes); err != nil {
		t.Fatalf("capture workspace apply form: %v", err)
	}
	return captured
}

// #792: after scrolling down a long model list (555 on EdenAI), "/glm" must
// show every match, not only the one the stale scroll offset leaves in view.
func TestModelPickerFilterAfterScrollingShowsEveryMatch(t *testing.T) {
	var choices []setupModelChoice
	var matches []string
	for i := range 555 {
		id := fmt.Sprintf("model-%03d", i)
		if i%100 == 7 {
			id = fmt.Sprintf("zai/glm-%d", i)
			matches = append(matches, id)
		}
		choices = append(choices, setupModelChoice{Provider: codebox.ProviderOpenAICompatible, ID: id, RefID: id, Name: id, Group: "EdenAI"})
	}
	for _, scroll := range []struct {
		name string
		key  tea.Key
		n    int
	}{
		{"end", tea.Key{Code: 'G', Text: "G"}, 1},
		{"100 down arrows", tea.Key{Code: tea.KeyDown}, 100},
	} {
		t.Run(scroll.name, func(t *testing.T) {
			run := huhRun
			t.Cleanup(func() { huhRun = run })
			var view string
			huhRun = func(form *huh.Form) error {
				form = form.WithTheme(codeboxTheme{}).WithKeyMap(frenchKeyMap())
				form.Init()
				_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
				for range scroll.n {
					_, _ = form.Update(tea.KeyPressMsg(scroll.key))
				}
				for _, r := range "/glm" {
					_, _ = form.Update(tea.KeyPressMsg(tea.Key{Code: r, Text: string(r)}))
				}
				view = ansi.Strip(form.View())
				return huh.ErrUserAborted
			}
			_, _ = setupModelPickerRun(setupModelPicker{choices: choices, selected: map[string]bool{}})
			for _, id := range matches {
				if !strings.Contains(view, "EdenAI — "+id) {
					t.Fatalf("match %s hidden after /glm:\n%s", id, view)
				}
			}
			if strings.Contains(view, "model-") {
				t.Fatalf("a non-matching model is still listed:\n%s", view)
			}
		})
	}
}
