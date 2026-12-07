package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// cleanStateTTYFn and confirmDeletePatchesFn are test seams for the patch
// question `codebox clean` asks before deleting the instance state (#778).
var cleanStateTTYFn = isTTY
var confirmDeletePatchesFn = confirmDeletePatches

// confirmDeletePatches asks whether the agent-work patches go too. The default
// is Non: they hold agent work not yet applied to the project.
func confirmDeletePatches() (bool, error) {
	if wizardHuhFn() {
		return huhConfirm("Supprimer aussi ces patchs ?", "Ils contiennent le travail de l'agent pas encore appliqué au projet.", false)
	}
	fmt.Print("Supprimer aussi ces patchs ? (o/N) ")
	reply, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(reply)) {
	case "o", "oui", "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// cleanInstanceState deletes the host state of the cleaned sandbox's instance,
// binding approvals included, so a later project with the same instance name
// is asked again (#778). Agent-work patches are listed first and kept unless
// the user, in a terminal, explicitly asks to delete them.
func cleanInstanceState(b codebox.Backend) error {
	named, ok := b.(interface{ InstanceName() string })
	if !ok {
		return nil
	}
	instance := named.InstanceName()
	stateDir := codebox.DefaultStateDir()
	patches, err := codebox.InstanceStateKeptPatches(stateDir, instance)
	if err != nil {
		return fmt.Errorf("lecture de l'état local de %s : %w", instance, err)
	}
	keep := false
	if len(patches) > 0 {
		fmt.Println("Patchs de l'agent trouvés :")
		for _, p := range patches {
			fmt.Printf("  %s\n", p)
		}
		keep = true
		if cleanStateTTYFn() {
			// An aborted or failed prompt is not a yes.
			remove, cerr := confirmDeletePatchesFn()
			keep = cerr != nil || !remove
		}
	}
	removed, err := codebox.RemoveInstanceState(stateDir, instance, keep)
	if err != nil {
		return fmt.Errorf("suppression de l'état local de %s : %w", instance, err)
	}
	if removed {
		fmt.Printf("État local de %s supprimé.\n", instance)
	}
	if keep {
		fmt.Println("Patchs conservés :")
		for _, p := range patches {
			fmt.Printf("  %s\n", p)
		}
	}
	return nil
}
