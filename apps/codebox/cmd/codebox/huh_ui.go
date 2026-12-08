package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"reflect"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// huh_ui.go renders the interactive surfaces with charmbracelet/huh forms
// (issue #133). The legacy setup and project-wizard helpers retain line prompts
// for their explicit compatibility paths and tests. The combined first run is
// Huh-only: scripted initialization uses flags plus --yes instead of a second
// line renderer (#461).
//
// wizardHuhFn decides which legacy wizard surface runs. Tests stub it to false;
// the combined entry point rejects that mode rather than reading piped answers.
var wizardHuhFn = func() bool { return !wizardNoColor && isTTY() && stdoutIsTTY() }

// wizardNoColor is set by setup --no-color: the huh renderer styles its
// output, so the flag keeps the plain line renderer even on a terminal.
var wizardNoColor bool

// huhRun runs a form with its renderer bound to stdout. The routing check
// (wizardHuhFn) requires stdout to be a terminal, but huh's default
// renderer writes to stderr; binding the renderer to stdout keeps the
// check and the output on the same stream, so `2>file` cannot hide the
// form while it waits for input.
// It is a package variable so tests can capture the form instead of
// rendering it: which fields a project gets is the testable part, and it
// needs no terminal.
var huhRun = func(form *huh.Form) error {
	return form.WithTheme(codeboxTheme{}).WithKeyMap(frenchKeyMap()).
		WithProgramOptions(tea.WithOutput(os.Stdout)).Run()
}

// codeboxTheme is the single design shared by every interactive screen
// (#445): DSFR blue for titles and selectors, green for checked options,
// and explicit [ ]/[x] checkboxes so a multi-select cannot be mistaken
// for a plain list. The prefixes are theme-only overrides — huh renders
// SelectedPrefix.String()/UnselectedPrefix.String() directly, so no fork
// or custom field is needed.
type codeboxTheme struct{}

// codeboxThemeStyles memoizes the two variants: huh calls Theme for every
// option it renders, so rebuilding them made a 555-model list lag behind the
// keyboard (#792). huh only reads the returned styles.
var codeboxThemeStyles [2]struct {
	once   sync.Once
	styles *huh.Styles
}

func (codeboxTheme) Theme(isDark bool) *huh.Styles {
	variant := &codeboxThemeStyles[0]
	if isDark {
		variant = &codeboxThemeStyles[1]
	}
	variant.once.Do(func() { variant.styles = buildCodeboxTheme(isDark) })
	return variant.styles
}

func buildCodeboxTheme(isDark bool) *huh.Styles {
	styles := huh.ThemeCharm(isDark)
	blue := lipgloss.Color("#6A6AF4")
	muted := lipgloss.Color("#9C9C9C")
	green := lipgloss.Color("#00A95F")

	styles.Group.Title = styles.Group.Title.Foreground(blue).Bold(true)
	styles.Focused.Title = styles.Focused.Title.Foreground(blue).Bold(true)
	styles.Focused.NoteTitle = styles.Focused.NoteTitle.Foreground(blue).Bold(true)
	styles.Focused.Description = styles.Focused.Description.Foreground(muted)
	styles.Focused.SelectSelector = styles.Focused.SelectSelector.Foreground(blue).Bold(true)
	styles.Focused.MultiSelectSelector = styles.Focused.MultiSelectSelector.Foreground(blue).Bold(true)
	styles.Focused.SelectedOption = styles.Focused.SelectedOption.Foreground(green)
	styles.Focused.SelectedPrefix = styles.Focused.SelectedPrefix.Foreground(green).SetString("[x] ")
	styles.Focused.UnselectedPrefix = styles.Focused.UnselectedPrefix.SetString("[ ] ")
	styles.Blurred.SelectedPrefix = styles.Blurred.SelectedPrefix.Foreground(green).SetString("[x] ")
	styles.Blurred.UnselectedPrefix = styles.Blurred.UnselectedPrefix.SetString("[ ] ")
	styles.Focused.FocusedButton = styles.Focused.FocusedButton.Background(blue).Foreground(lipgloss.Color("#FFFFFF")).Bold(true)
	styles.Focused.TextInput.Prompt = styles.Focused.TextInput.Prompt.Foreground(blue)
	return styles
}

// frenchKeyMap translates the help bar and disables single-select filtering:
// the wizard's lists are short, and the stock English "/ filter" hint misled
// testers (#445). Multi-select filtering stays available — the MCP and
// dotenv lists can grow, and the resize regressions exercise it.
func frenchKeyMap() *huh.KeyMap {
	keys := huh.NewDefaultKeyMap()
	keys.Quit.SetHelp("ctrl+c", "quitter")
	keys.Select.Up.SetHelp("↑", "haut")
	keys.Select.Down.SetHelp("↓", "bas")
	keys.Select.Filter.SetEnabled(false)
	keys.Select.SetFilter.SetEnabled(false)
	keys.Select.ClearFilter.SetEnabled(false)
	keys.Select.Next.SetHelp("entrée", "continuer")
	keys.Select.Prev.SetHelp("maj+tab", "précédent")
	keys.Select.Submit.SetHelp("entrée", "continuer")
	keys.Select.HalfPageUp.SetHelp("ctrl+u", "½ page haut")
	keys.Select.HalfPageDown.SetHelp("ctrl+d", "½ page bas")
	keys.Select.GotoTop.SetHelp("g/début", "début")
	keys.Select.GotoBottom.SetHelp("G/fin", "fin")
	keys.MultiSelect.Up.SetHelp("↑", "haut")
	keys.MultiSelect.Down.SetHelp("↓", "bas")
	keys.MultiSelect.Toggle.SetHelp("espace", "cocher")
	keys.MultiSelect.Filter.SetHelp("/", "filtrer")
	keys.MultiSelect.SetFilter.SetHelp("esc", "valider le filtre")
	keys.MultiSelect.ClearFilter.SetHelp("esc", "effacer le filtre")
	keys.MultiSelect.Next.SetHelp("entrée", "continuer")
	keys.MultiSelect.Prev.SetHelp("maj+tab", "précédent")
	keys.MultiSelect.Submit.SetHelp("entrée", "continuer")
	keys.MultiSelect.SelectAll.SetHelp("ctrl+a", "tout cocher")
	keys.MultiSelect.SelectNone.SetHelp("ctrl+a", "tout décocher")
	keys.MultiSelect.HalfPageUp.SetHelp("ctrl+u", "½ page haut")
	keys.MultiSelect.HalfPageDown.SetHelp("ctrl+d", "½ page bas")
	keys.MultiSelect.GotoTop.SetHelp("g/début", "début")
	keys.MultiSelect.GotoBottom.SetHelp("G/fin", "fin")
	keys.Input.AcceptSuggestion.SetHelp("ctrl+e", "compléter")
	keys.Input.Next.SetHelp("entrée", "continuer")
	keys.Input.Prev.SetHelp("maj+tab", "précédent")
	keys.Input.Submit.SetHelp("entrée", "continuer")
	keys.Confirm.Next.SetHelp("entrée", "continuer")
	keys.Confirm.Prev.SetHelp("maj+tab", "précédent")
	keys.Confirm.Submit.SetHelp("entrée", "continuer")
	keys.Confirm.Toggle.SetHelp("←/→", "choisir")
	// Accept/Reject keep their y/n keys and labels: huh's Confirm view
	// rewrites their help from the field's Affirmative/Negative strings on
	// every render, and every codebox confirm already says "Oui"/"Non".
	keys.Note.Next.SetHelp("entrée", "continuer")
	keys.Note.Prev.SetHelp("maj+tab", "précédent")
	keys.Note.Submit.SetHelp("entrée", "continuer")
	return keys
}

// escBackInput makes Esc go back to the previous field (#763), so a typo in
// the name can be fixed from the URL field. Huh binds Esc to nothing here.
type escBackInput struct {
	*huh.Input
}

func (i *escBackInput) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.String() == "esc" {
		return i, huh.PrevField
	}
	_, cmd := i.Input.Update(msg)
	return i, cmd
}

// escBackSecret ends a secret form on Esc when back is set (#763).
type escBackSecret struct {
	*huh.Input
	back *bool
}

func (s *escBackSecret) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && s.back != nil && key.String() == "esc" {
		*s.back = true
		return s, huh.NextField
	}
	_, cmd := s.Input.Update(msg)
	return s, cmd
}

// resizeCursorMultiSelect compensates for huh 2.0.3 resizing a MultiSelect's
// viewport without bringing its current option back into view.
type resizeCursorMultiSelect struct {
	*huh.MultiSelect[string]
}

func (m *resizeCursorMultiSelect) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	_, cmd := m.MultiSelect.Update(msg)
	switch msg.(type) {
	case tea.WindowSizeMsg:
		m.ensureCursorVisible()
	case tea.KeyPressMsg:
		m.clampScrollToOptions()
	}
	return m, cmd
}

// clampScrollToOptions fixes huh 2.0.3 keeping the scroll offset when a
// filter shortens the list (#792): after scrolling down a long list, "/glm"
// left the matches above the window, padded with blank rows.
func (m *resizeCursorMultiSelect) clampScrollToOptions() {
	viewport := m.multiSelectViewport()
	if viewport == nil || viewport.YOffset() == 0 {
		return
	}
	lastOption := -1
	for i, line := range strings.Split(ansi.Strip(viewport.GetContent()), "\n") {
		if strings.Contains(line, "[ ]") || strings.Contains(line, "[x]") {
			lastOption = i
		}
	}
	if maxOffset := max(0, lastOption+1-viewport.Height()); viewport.YOffset() > maxOffset {
		viewport.SetYOffset(maxOffset)
		m.ensureCursorVisible()
	}
}

// multiSelectViewport accesses huh's existing viewport by field name. Huh does
// not expose a visibility-only resize operation; keeping this in one adapter
// avoids changing the cursor, filter, options, or selection.
func (m *resizeCursorMultiSelect) multiSelectViewport() *viewport.Model {
	field := reflect.ValueOf(m.MultiSelect).Elem().FieldByName("viewport")
	if !field.IsValid() || field.Type() != reflect.TypeOf(viewport.Model{}) {
		return nil
	}
	return (*viewport.Model)(unsafe.Pointer(field.UnsafeAddr()))
}

func (m *resizeCursorMultiSelect) ensureCursorVisible() {
	viewport := m.multiSelectViewport()
	if viewport == nil {
		return
	}
	content := ansi.Strip(viewport.GetContent())
	cursorLine := -1
	for i, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "┃"))
		if strings.HasPrefix(line, ">") && (strings.Contains(line, "[ ]") || strings.Contains(line, "[x]")) {
			cursorLine = i
			break
		}
	}
	if cursorLine < 0 || viewport.Height() <= 0 {
		return
	}
	offset, height := viewport.YOffset(), viewport.Height()
	if cursorLine < offset {
		viewport.ScrollUp(offset - cursorLine)
	} else if cursorLine >= offset+height {
		viewport.ScrollDown(cursorLine + 1 - offset - height)
	}
}

func keepMultiSelectCursorOnResize(field *huh.MultiSelect[string]) huh.Field {
	return &resizeCursorMultiSelect{MultiSelect: field}
}

var initSkillDescriptions = map[string]string{
	"official/securite-developpement": "règles de sécurité de l'État, issues des guides ANSSI",
	"official/anssi-guides":           "trouver le bon guide ANSSI et le citer",
	"official/rgaa":                   "accessibilité numérique (RGAA)",
	"official/react-dsfr":             "interfaces React au Design System de l'État (DSFR)",
	"official/lasuite-ui-kit":         "interfaces des applications La Suite (Docs, Drive…)",
	"official/datagouv-apis":          "utiliser les API de data.gouv.fr",
}

var initSkillOrder = []string{
	"official/securite-developpement", "official/anssi-guides", "official/rgaa",
	"official/react-dsfr", "official/lasuite-ui-kit", "official/datagouv-apis",
}

func initSkillOptions(catalogue []codebox.ProjectSkill) []huh.Option[string] {
	known := make(map[string]bool, len(catalogue))
	for _, skill := range catalogue {
		known[skill.ID] = true
	}
	options := make([]huh.Option[string], 0, len(initSkillOrder))
	for _, id := range initSkillOrder {
		if known[id] {
			options = append(options, huh.NewOption(strings.TrimPrefix(id, "official/")+"   "+initSkillDescriptions[id], id))
		}
	}
	return options
}

func initSkillInCatalogue(catalogue []codebox.ProjectSkill, id string) bool {
	for _, skill := range catalogue {
		if skill.ID == id {
			return true
		}
	}
	return false
}

func retainedInitSkillIDs(selected []string, options []huh.Option[string]) []string {
	offered := make(map[string]bool, len(options))
	for _, option := range options {
		offered[option.Value] = true
	}
	var retained []string
	for _, id := range selected {
		if !offered[id] {
			retained = append(retained, id)
		}
	}
	return retained
}

func retainedSkillOptions(options []huh.Option[string], selected []string) []huh.Option[string] {
	retained := append([]huh.Option[string](nil), options...)
	seen := make(map[string]bool, len(options)+len(selected))
	for _, option := range options {
		seen[option.Value] = true
	}
	for _, id := range selected {
		if !seen[id] {
			retained = append(retained, huh.NewOption(id+" (déjà configurée, non proposée)", id))
			seen[id] = true
		}
	}
	return retained
}

// initExpertFlags reports whether the invocation provided an expert setting
// through a flag (#312). The step counters are omitted and the recap keeps
// its technical detail for those runs. The displayed root never skips a step,
// so it is not part of the signal.
func initExpertFlags(opts initOptions) bool {
	for _, field := range []string{"runtime", "isolation", "harness", "model", "cpus", "memory-mb", "credential-ref", "github", "skills", "mcps"} {
		if opts.Set[field] {
			return true
		}
	}
	return false
}

// initStepPrefix numbers the legacy five-step project wizard or, for the
// combined flow, its skills step within the three-step first run ([3/3]).
// When an expert setting or an entire step comes from a flag, the counter is
// omitted rather than risk a misleading number (#312).
func initStepPrefix(opts initOptions, step int) string {
	if initExpertFlags(opts) {
		return ""
	}
	if opts.Combined {
		return fmt.Sprintf("[%d/3] ", step)
	}
	return fmt.Sprintf("[%d/5] ", step)
}

// initHarnessStepTitle is the harness screen title with the same counter rule
// as the other steps (#312).
func initHarnessStepTitle(opts initOptions) string {
	return initStepPrefix(opts, 1) + "Agent"
}

// initVMStepTitle is the VM screen title with the same counter rule as the
// other steps (#312).
func initVMStepTitle(opts initOptions) string {
	return initStepPrefix(opts, 2) + "Sandbox"
}

func initSkillsStepTitle(opts initOptions) string {
	return initStepPrefix(opts, 3)
}

// GitHub is conditional on a repository remote and stays outside the three
// default steps, so the combined flow gives it no contradictory counter.
func initGitHubStepTitle(opts initOptions) string {
	if opts.Combined {
		return "GitHub (facultatif)"
	}
	return initStepPrefix(opts, 5) + "GitHub (facultatif)"
}

func newProjectSkillsMultiSelect(skillOptions []huh.Option[string], value *[]string, stepPrefix string) *huh.MultiSelect[string] {
	// Title must precede TitleFunc: Title() clears the function. huh 2.0.3
	// only fills a TitleFunc value after the first key press (#739).
	return huh.NewMultiSelect[string]().
		Title(initSkillsTitle(len(*value), stepPrefix)).
		TitleFunc(func() string { return initSkillsTitle(len(*value), stepPrefix) }, value).
		Description("Choisissez des compétences à ajouter à l'agent de code. Modifiable ultérieurement. Source : https://github.com/etalab-ia/skills").
		Height(len(skillOptions) + 10).
		Filterable(true).
		Options(skillOptions...).
		Value(value)
}

func initSkillsTitle(count int, stepPrefix string) string {
	return fmt.Sprintf("%sSkills (facultatif) — %s", stepPrefix, strings.TrimSuffix(initSkillsCountLabel(count), "."))
}

func keepEmptyInitSkillsForRetry(answers *codebox.InitAnswers) {
	answers.Skills = nil
	answers.SkillsSet = true
}

// commitInitHuhSkills copies the skills group's submitted values into
// answers. It runs when the user LEAVES the skills selection, before the
// empty-selection confirmation (#307), so a declined
// confirmation reopens the form with every other answer kept. It matches the
// line wizard's "Enter keeps" semantics: a submission only marks a value
// explicit when it differs from the seeded value, and huh rebuilds a
// MultiSelect's value in its own option order, so it compares as sets.
// It reports whether the submission needs the zero-skills confirmation.
func commitInitHuhSkills(opts initOptions, answers *codebox.InitAnswers, skills []string, skillsLocalOnly bool, skillOptions []huh.Option[string], skipSkills bool) bool {
	needsSkillsConfirm := false
	if !skipSkills {
		selectedSkills := append([]string(nil), skills...)
		answers.SkillsSet = answers.SkillsSet || !equalStringSets(answers.Skills, selectedSkills)
		answers.Skills = selectedSkills
		answers.RetainedSkills = retainedInitSkillIDs(selectedSkills, skillOptions)
		needsSkillsConfirm = !opts.Combined && len(skills) == 0
	}
	if !opts.Set["skills-storage"] {
		answers.SkillsLocalOnlySet = answers.SkillsLocalOnlySet || answers.SkillsLocalOnly != skillsLocalOnly
		answers.SkillsLocalOnly = skillsLocalOnly
	}
	return needsSkillsConfirm
}

// initEmptySkillsConfirmFn asks the zero-skills confirmation (#307). It is a
// var so tests can place the question in the form sequence and script its
// answer, the same pattern as huhRun.
var initEmptySkillsConfirmFn = func() (bool, error) {
	return huhConfirm("Aucune skill sélectionnée. Continuer sans skill ?", "Appuyez sur Entrée pour continuer, ou choisissez non pour revenir à la sélection.", true)
}

func newInitSkillsGroup(skillOptions []huh.Option[string], skills *[]string, skillsLocalOnly *bool, includeSkills, includeStorage bool, stepPrefix string) *huh.Group {
	fields := make([]huh.Field, 0, 2)
	if includeSkills {
		fields = append(fields, newProjectSkillsMultiSelect(skillOptions, skills, stepPrefix))
	}
	if includeStorage {
		fields = append(fields, huh.NewSelect[bool]().
			Title("Où enregistrer les skills ?").
			Description("Avec le projet : elles sont versionnées et un coéquipier qui clone le projet les retrouve. Sur ce poste uniquement : rien n'est ajouté au repo.").
			Options(huh.NewOption("Avec le projet", false), huh.NewOption("Sur ce poste uniquement", true)).
			Value(skillsLocalOnly))
	}
	if len(fields) == 0 {
		return nil
	}
	return huh.NewGroup(fields...).Title("Skills")
}

// stdoutIsTTY reports whether standard output is a terminal, using the same
// character-device test as isTTY.
func stdoutIsTTY() bool {
	return isTTYFile(os.Stdout)
}

// huhSecret reads one hidden secret through a huh form. It returns
// ErrUserAborted when the user cancels.
func huhSecret(title, description string) (string, error) {
	return huhSecretOrBack(title, description, nil)
}

// huhSecretOrBack is huhSecret where Esc ends the form and sets *back, so
// the caller can return to the previous screen (#763). A nil back keeps Esc
// inert.
func huhSecretOrBack(title, description string, back *bool) (string, error) {
	var value string
	err := huhRun(huh.NewForm(
		huh.NewGroup(
			&escBackSecret{huh.NewInput().
				Title(title).
				Description(description).
				EchoMode(huh.EchoModePassword).
				Value(&value), back},
		),
	))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(value), nil
}

// huhConfirm asks one yes/no question. It returns ErrUserAborted when the
// user cancels.
func huhConfirm(title, description string, defaultYes bool) (bool, error) {
	var value bool = defaultYes
	err := huhRun(huh.NewForm(
		huh.NewGroup(
			huh.NewConfirm().
				Title(title).
				Description(description).
				Affirmative("Oui").
				Negative("Non").
				Value(&value),
		),
	))
	if err != nil {
		return false, err
	}
	return value, nil
}

func initModelDisplayName(model string) string {
	if model == "" {
		return "modèle par défaut de setup"
	}
	id := canonicalAlbertModelRef(model)
	short := strings.TrimPrefix(id, "albert/")
	for _, choice := range codebox.CuratedAlbertModels() {
		if choice.OpenCodeID == short {
			return choice.Name
		}
	}
	return id
}

const (
	initLocalServerCustomSentinel = "__codebox_local_server_custom__"
)

func localProviderSetting(providers []codebox.ProviderSettings) (codebox.ProviderSettings, bool) {
	for _, p := range providers {
		if p.Kind == codebox.ProviderLocal {
			return p, true
		}
	}
	return codebox.ProviderSettings{}, false
}

// runtimeInstallHintFn is the seam the VM step uses to flag
// a chosen runtime that is not installed on this host. Tests stub it so the
// check never depends on the machine running the test.
var runtimeInstallHintFn = codebox.RuntimeInstallCheck

func normalizeInitModelInput(value string) string {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "default") || strings.EqualFold(value, "défaut") {
		return ""
	}
	return canonicalAlbertModelRef(value)
}

func validateInitModelInput(root, value string, harness codebox.Harness) (string, error) {
	model := normalizeInitModelInput(value)
	if model == "" {
		return "", nil
	}
	// A model the chosen harness cannot run is refused as it is typed, not at
	// the recap (#347): the answer would otherwise look accepted and then come
	// back as an error after the whole flow.
	if harness == codebox.HarnessPi {
		if reason := codebox.PiUnsupportedModelReason(model); reason != "" {
			return "", fmt.Errorf("%s. Ce modèle est écarté pour Pi : choisissez un autre modèle principal, ou OpenCode", reason)
		}
	}
	return catalogueModelWarningFn(root, model)
}

func effectiveInitRuntime(answers codebox.InitAnswers) codebox.Runtime {
	if answers.Runtime == "" {
		return codebox.RuntimeMicrosandbox
	}
	return answers.Runtime
}

func initRuntimeNotice(rt codebox.Runtime) string {
	var notice string
	if rt == codebox.RuntimeAgentVM {
		notice = "Avec un dossier partagé, l'agent voit tous les fichiers du projet, y compris .env.\n"
	}
	if installed, hint := runtimeInstallHintFn(rt); !installed && hint != "" {
		notice += fmt.Sprintf("La sandbox choisie (%s) n'est pas installée. Installez-la : %s", rt, hint)
	}
	return strings.TrimSpace(notice)
}

func effectiveInitHarness(answers codebox.InitAnswers) string {
	if answers.Harness == "" {
		return string(codebox.DefaultHarness)
	}
	return answers.Harness
}

// askHarnessStepHuh asks which agent harness to configure (#333, #176). Both
// harnesses are supported; OpenCode is the recommended choice because it is
// the historical one and the only one that can also run with partial
// isolation. The step has no flag: it is the wizard's first decision and
// always runs interactively.
func askHarnessStepHuh(opts initOptions, answers codebox.InitAnswers) (codebox.InitAnswers, error) {
	harness := effectiveInitHarness(answers)
	field := huh.NewSelect[string]().
		Title(initHarnessStepTitle(opts)).
		Description("OpenCode (complet) ou Pi (léger). Détails : https://github.com/etalab-ia/codebox#agent").
		Options(
			huh.NewOption("OpenCode (recommandé)", string(codebox.HarnessOpenCode)),
			huh.NewOption("Pi", string(codebox.HarnessPi)),
		).
		Value(&harness)
	if err := huhRun(huh.NewForm(huh.NewGroup(field))); err != nil {
		return answers, err
	}
	answers.Harness = harness
	return answers, nil
}

// initHarnessValue resolves the wizard's harness answer to the typed value.
// An unrecognised answer cannot reach here (the steps validate it), so the
// default is the honest fallback rather than an error the caller must handle.
func initHarnessValue(answers codebox.InitAnswers) codebox.Harness {
	resolved, err := codebox.ResolveHarness(effectiveInitHarness(answers))
	if err != nil {
		return codebox.DefaultHarness
	}
	return resolved
}

func initRuntimeOptionsForOS(goos string) []huh.Option[string] {
	options := []huh.Option[string]{huh.NewOption("Microsandbox (recommandé)", string(codebox.RuntimeMicrosandbox))}
	if goos == "darwin" || goos == "linux" {
		options = append(options, huh.NewOption("agent-vm : VM Lima (expérimental)", string(codebox.RuntimeAgentVM)))
	}
	return options
}

// askVMStepHuh asks which isolated machine runs the agent (#333). It is
// skipped when --runtime came from the command line. Microsandbox is
// recommended: it copies the project with .env and secrets excluded;
// agent-vm shares the whole project folder with the VM. The GitHub step adapts
// to the choice at runtime, so no cross-step validation runs here.
func askVMStepHuh(opts initOptions, answers codebox.InitAnswers) (codebox.InitAnswers, error) {
	if opts.Set["runtime"] {
		return answers, nil
	}
	current := effectiveInitRuntime(answers)
	if _, err := codebox.ResolveRuntime("", string(current)); err != nil {
		current = codebox.RuntimeMicrosandbox
	}
	runtime := string(current)
	description := "Microsandbox : copie filtrée du projet, démarrage rapide. Détails : https://github.com/etalab-ia/codebox#sandbox"
	if notice := initRuntimeNotice(current); notice != "" {
		description += "\n" + notice
	}
	field := huh.NewSelect[string]().
		Title(initVMStepTitle(opts)).
		Description(description).
		Options(initRuntimeOptionsForOS(goruntime.GOOS)...).
		Value(&runtime)
	if err := huhRun(huh.NewForm(huh.NewGroup(field))); err != nil {
		return answers, err
	}
	answers.Runtime = codebox.Runtime(runtime)
	return answers, nil
}

// askInitQuestionsHuh renders the init wizard as one huh form. Groups the
// command line did not supply are omitted structurally (never added to the
// form), so a partial `codebox init --runtime agent-vm` form shows only the
// unanswered questions, matching the line path's skip semantics — and the
// omission also holds in huh's accessible runner, which ignores hide
// predicates.
func askInitQuestionsHuh(opts initOptions, answers codebox.InitAnswers) (codebox.InitAnswers, error) {
	// The catalogue and curated MCP list do not depend on the project
	// root, so they are fetched once outside the reseed loop below.
	var catalogue []codebox.ProjectSkill
	var catalogueErr error
	if !opts.Set["skills"] {
		catalogue, catalogueErr = projectSkillCatalogueFn(context.Background())
		if catalogueErr != nil {
			fmt.Fprintf(os.Stderr, "Attention : le catalogue de skills pinné du projet est indisponible : %v\n", catalogueErr)
		} else {
			for _, skill := range catalogue {
				answers.KnownSkills = append(answers.KnownSkills, skill.ID)
			}
		}
	}

	// A failed catalogue must not clear an existing selection: huh rebuilds
	// a MultiSelect's value from its options on submit, so an empty option
	// list would wipe skills the project already pins. Skip the field
	// instead and leave the answers untouched.
	skipSkills := shouldSkipSkillsField(opts, catalogueErr)

	skillOptions := initSkillOptions(catalogue)

	// An accepted empty-skills decision is kept for the rest of the form; the
	// combined flow submits empty selections directly.
	emptySkillsConfirmed := false
	// The form runs in a loop: when the user changes the project root, the
	// answers are reseeded from the target project's manifest (matching
	// the line wizard) and the form reopens with the reseeded defaults.
	showStepLines := opts.Combined
	step5Printed := false
	for {
		// The harness and VM steps (non-combined only) open the wizard (#333):
		// they run before the project form so the on-screen order matches
		// [1/5]..[5/5]. A root change reseeds the answers and reopens these
		// steps with the new project's manifest defaults.
		var stepErr error
		if opts.Set["harness"] {
			// --harness answered the question: skip it so the counter and the
			// on-screen order match what the user still has to decide.
			answers.Harness = opts.Harness
		} else if !opts.Combined {
			// The combined first run uses OpenCode by default with no Agent
			// screen (#614): answers.Harness keeps its seeded value (manifest or
			// empty), and an empty value resolves to OpenCode via
			// codebox.ResolveHarness("") when the manifest is written.
			answers, stepErr = askHarnessStepHuh(opts, answers)
		}
		if stepErr != nil {
			return answers, stepErr
		}
		if !opts.Combined {
			// The combined first run uses Microsandbox by default with no
			// Sandbox screen (#614): answers.Runtime keeps its seeded value
			// (manifest or --runtime), and an empty value resolves to
			// Microsandbox via codebox.ResolveRuntime when the manifest is written.
			answers, stepErr = askVMStepHuh(opts, answers)
			if stepErr != nil {
				return answers, stepErr
			}
		}
		// Local copies the form binds to; written back to answers on success.
		// The root field starts empty each pass: an empty submission keeps the
		// current root, matching the line wizard's default-in-prompt behavior.
		root := ""
		skills := append([]string(nil), answers.Skills...)
		skillsLocalOnly := answers.SkillsLocalOnly

		if !answers.SkillsSet {
			current, err := currentProjectSkillSelection(answers.Root)
			if err != nil {
				return answers, fmt.Errorf("impossible de lire les skills actuelles du projet : %w", err)
			}
			skills = current
			// The comparison baseline below must match what the form
			// actually shows: an unchanged submission must not look
			// like a new selection and re-resolve existing pins.
			answers.Skills = append([]string(nil), current...)
			if !opts.Combined && len(current) == 0 && !projectManifestExists(answers.Root) && initSkillInCatalogue(catalogue, "official/securite-developpement") {
				skills = []string{"official/securite-developpement"}
			}
		}
		skillOptionsPass := retainedSkillOptions(skillOptions, skills)

		// The combined first run asks no project root (#614): the root is the
		// current folder or --root, so rootChanged stays false below and the
		// reseed branch only serves the non-combined wizard.
		var rootGroup *huh.Group
		if !opts.Set["root"] && !opts.Combined {
			rootGroup = huh.NewGroup(
				huh.NewInput().
					Title("Racine du projet").
					Description(fmt.Sprintf("Dossier qui contient le manifeste et la configuration de la sandbox. Laissez vide pour conserver %s.", answers.Root)).
					Placeholder(answers.Root).
					Value(&root),
			).Title("Projet")
		}

		// Runtime, isolation, model, resources and the credential reference
		// are expert settings: they no longer appear in the default path and
		// live behind the review's "Réglages avancés" entry (#170).

		skillsGroup := newInitSkillsGroup(skillOptionsPass, &skills, &skillsLocalOnly,
			!opts.Set["skills"] && !skipSkills, !opts.Combined && !opts.Set["skills-storage"], initSkillsStepTitle(opts))

		// Groups are omitted structurally rather than via WithHideFunc:
		// huh's accessible runner (TERM=dumb) iterates every group and
		// never evaluates hide predicates, so a hidden group would still
		// prompt there and its submitted value would override the flag.
		//
		// The root and skills groups run in one form (#307): the
		// empty-skills confirmation belongs to the moment the user leaves the
		// skills selection, not after the whole form.
		var skillsFormGroups []*huh.Group
		for _, g := range []*huh.Group{rootGroup, skillsGroup} {
			if g != nil {
				skillsFormGroups = append(skillsFormGroups, g)
			}
		}
		if len(skillsFormGroups) > 0 {
			if err := huhRun(huh.NewForm(skillsFormGroups...)); err != nil {
				return answers, err
			}
		}

		// Write the form's answers back; a root change re-seeds every other
		// answer from the target project's manifest (matching the line
		// wizard) and reopens the form with the reseeded defaults.
		newRoot := strings.TrimSpace(root)
		if newRoot == "" {
			newRoot = answers.Root
		}
		rootChanged := newRoot != answers.Root
		if rootChanged {
			resolved, resolveErr := reseedInitAnswersForRootChange(opts, answers, newRoot)
			if resolveErr != nil {
				return answers, resolveErr
			}
			answers = resolved
			// Flags keep their explicit selection across a root change;
			// only interactively seeded values are reseeded from the new
			// project's manifest.
			if !opts.Set["skills"] {
				answers.SkillsSet = false
			}
			if !opts.Set["mcps"] {
				answers.MCPsSet = false
			}
			emptySkillsConfirmed = false
			continue
		}
		answers.Root = newRoot
		// Commit the skills answers BEFORE the confirmation: a declined
		// confirmation reopens the form, which reseeds from answers, so the
		// storage choice and the other answers must already be safe (#307).
		needsSkillsConfirm := commitInitHuhSkills(opts, &answers, skills, skillsLocalOnly, skillOptions, skipSkills)
		if len(skills) > 0 {
			emptySkillsConfirmed = false
		}
		if needsSkillsConfirm && !emptySkillsConfirmed {
			proceed, err := initEmptySkillsConfirmFn()
			if err != nil {
				return answers, err
			}
			if !proceed {
				keepEmptyInitSkillsForRetry(&answers)
				continue
			}
			answers.Skills = nil
			answers.SkillsSet = true
			emptySkillsConfirmed = true
		}
		if showStepLines && !step5Printed {
			fmt.Printf("[3/3] Skills : %s ✅\n", formatInitSelectionSummary(answers.Skills, "aucune"))
			step5Printed = true
		}
		// The GitHub step is a distinct screen, not a field of the main
		// form: it renders one of the four situations and verifies on that
		// screen (#169). It runs after the main form so the [1/5]..[5/5]
		// order on screen matches the flow, and its own screens never throw
		// away the answers already collected (#155).
		// The combined first run never shows it (#654): GitHub stays opt-in through --github.
		if !opts.Set["github"] {
			if opts.Combined {
				answers.GitHubWorkflow = false
				answers.GitHubRemote = codebox.GitHubRemote{}
			} else {
				var err error
				answers, err = askGitHubStepHuh(answers, initGitHubStepTitle(opts))
				if err != nil {
					return answers, err
				}
			}
		}
		return answers, nil
	}
}

func formatInitSelectionSummary(items []string, emptyLabel string) string {
	if len(items) == 0 {
		return emptyLabel
	}
	return strings.Join(items, ", ")
}

func parsePositiveInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// equalStringSets reports whether two slices hold the same strings
// regardless of order, without mutating its inputs.
func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	sortedA := append([]string(nil), a...)
	sortedB := append([]string(nil), b...)
	slices.Sort(sortedA)
	slices.Sort(sortedB)
	return slices.Equal(sortedA, sortedB)
}

// shouldSkipSkillsField reports whether the skills MultiSelect must be
// omitted from the form: either the flag supplied the selection, or the
// catalogue fetch failed and an empty option list would clobber the
// project's existing skills on submit.
func shouldSkipSkillsField(opts initOptions, catalogueErr error) bool {
	return opts.Set["skills"] || catalogueErr != nil
}

// askGitHubStepHuh renders the GitHub step (3.9) as its own screen with one
// distinct form per situation (#169). It verifies on that screen, so a
// refusal or a re-verify never throws away the other answers (#155).
func askGitHubStepHuh(answers codebox.InitAnswers, title string) (codebox.InitAnswers, error) {
	for {
		probe := githubInitProbeFn(answers.Root)
		switch {
		case !gitHubAvailableForRuntime(answers.Runtime):
			// Same rule as the line wizard: Microsandbox-only capability, so
			// the screen states it rather than letting the review fail after
			// every other answer (#155).
			choice := "continue"
			err := huhRun(huh.NewForm(
				huh.NewGroup(
					huh.NewNote().
						Title(title).
						Description(fmt.Sprintf("Le partage de modifications par GitHub n'est pas disponible avec %s.\nIl fonctionne avec Microsandbox, qui travaille sur une copie isolée du projet. Avec agent-vm, le dossier du projet est monté dans la sandbox : vous récupérez les modifications directement dans votre dossier.", string(answers.Runtime))),
					huh.NewSelect[string]().
						Title("GitHub").
						Options(
							huh.NewOption("Continuer sans GitHub", "continue"),
							huh.NewOption("Quitter pour changer de type de sandbox", "quit"),
						).
						Value(&choice),
				),
			))
			if err != nil {
				return answers, err
			}
			if choice == "quit" {
				return answers, fmt.Errorf("vous avez quitté l'assistant ; rien n'a été écrit")
			}
			answers.GitHubWorkflow = false
			answers.GitHubRemote = codebox.GitHubRemote{}
			return answers, nil
		case !probe.HasOrigin:
			answers.GitHubCase = 2
			choice := "continue"
			err := huhRun(huh.NewForm(
				huh.NewGroup(
					huh.NewNote().
						Title(title).
						Description("Ce projet n'est pas relié à GitHub.\nL'agent travaille sur une copie du projet. Pour récupérer ses modifications dans votre dossier, vous les relirez puis les appliquerez avec : codebox workspace apply"),
					huh.NewSelect[string]().
						Title("Que voulez-vous faire ?").
						Options(
							huh.NewOption("Continuer", "continue"),
							huh.NewOption("Quitter, relier le projet à GitHub, puis relancer : codebox init", "quit"),
						).
						Value(&choice),
				),
			))
			if err != nil {
				return answers, err
			}
			if choice == "quit" {
				return answers, fmt.Errorf("vous avez quitté l'assistant ; rien n'a été écrit")
			}
			answers.GitHubWorkflow = false
			answers.GitHubRemote = codebox.GitHubRemote{}
			return answers, nil
		case probe.TokenError != nil:
			answers.GitHubCase = 3
			// Same rule as the line wizard: a store that cannot be read is
			// not the same situation as having no token, and its remedy is
			// different. GitHub stays optional, so offer a way out.
			choice := "continue"
			err := huhRun(huh.NewForm(
				huh.NewGroup(
					huh.NewNote().
						Title(title).
						Description(fmt.Sprintf("Le mot de passe de votre poste protège les identifiants, et il n'a pas pu être lu.\nTant qu'il est verrouillé, codebox ne peut pas savoir si un token GitHub est disponible.\n\nDétail : %v", probe.TokenError)),
					huh.NewSelect[string]().
						Title("GitHub").
						Options(
							huh.NewOption("Continuer sans GitHub", "continue"),
							huh.NewOption("Quitter pour déverrouiller, puis relancer", "quit"),
						).
						Value(&choice),
				),
			))
			if err != nil {
				return answers, err
			}
			if choice == "quit" {
				return answers, fmt.Errorf("vous avez quitté l'assistant ; rien n'a été écrit")
			}
			answers.GitHubWorkflow = false
			answers.GitHubRemote = codebox.GitHubRemote{}
			return answers, nil
		case !probe.HasToken:
			answers.GitHubCase = 3
			choice := "later"
			err := huhRun(huh.NewForm(
				huh.NewGroup(
					huh.NewNote().
						Title(title).
						Description(fmt.Sprintf("Repo détecté : %s\nAucun token GitHub n'est enregistré sur ce poste.", gitHubRepoDisplay(probe.Remote))),
					huh.NewSelect[string]().
						Title("Token GitHub").
						Options(
							huh.NewOption("Plus tard (codebox auth add github)", "later"),
							huh.NewOption("Ajouter un token maintenant", "add"),
						).
						Value(&choice),
				),
			))
			if err != nil {
				return answers, err
			}
			if choice == "add" {
				// The stage reads the terminal directly when the TUI renders,
				// but the same code path also serves the line prompt: give it
				// a reader so it can never dereference nil if the renderer
				// changes under it.
				stored, _, _, err := githubTokenStage(context.Background(), initGitHubAddWizard(), bufio.NewReader(os.Stdin))
				if err != nil {
					return answers, err
				}
				if stored {
					continue
				}
			}
			answers.GitHubWorkflow = false
			answers.GitHubRemote = codebox.GitHubRemote{}
			return answers, nil
		case probe.Rights == codebox.GitHubRepoRightsOK:
			answers.GitHubCase = 1
			yes := true
			err := huhRun(huh.NewForm(
				huh.NewGroup(
					huh.NewNote().
						Title(title).
						Description(fmt.Sprintf("Repo détecté : %s\nToken GitHub : %s, droits vérifiés sur ce repo ✅", gitHubRepoDisplay(probe.Remote), gitHubAccountLabel(probe))),
					huh.NewConfirm().
						Title("Autoriser l'agent à push ses modifications sur une branche et à ouvrir une pull request en draft sur ce repo ?").
						Description("Vous gardez la main : rien n'est mergé sans votre accord.").
						Affirmative("Oui").
						Negative("Non").
						Value(&yes),
				),
			))
			if err != nil {
				return answers, err
			}
			answers.GitHubRemote = probe.Remote
			answers.GitHubWorkflow = yes
			return answers, nil
		default:
			answers.GitHubCase = 4
			choice := "continue"
			err := huhRun(huh.NewForm(
				huh.NewGroup(
					huh.NewNote().
						Title(title).
						Description(fmt.Sprintf("Repo détecté : %s\n%s", gitHubRepoDisplay(probe.Remote), gitHubRightsMessage(probe))),
					huh.NewSelect[string]().
						Title("Token GitHub").
						Options(
							huh.NewOption("Revérifier", "reverify"),
							huh.NewOption("Continuer sans GitHub", "continue"),
						).
						Value(&choice),
				),
			))
			if err != nil {
				return answers, err
			}
			if choice == "reverify" {
				continue
			}
			answers.GitHubWorkflow = false
			answers.GitHubRemote = codebox.GitHubRemote{}
			return answers, nil
		}
	}
}
