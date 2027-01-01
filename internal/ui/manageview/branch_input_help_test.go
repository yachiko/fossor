package manageview

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestBranchInputShowsItsOwnKeys(t *testing.T) {
	const input, tab = "esc cancel", "esc back"
	for _, flow := range branchInputFlows {
		t.Run(flow.name, func(t *testing.T) {
			m := newBranchesModel()
			openBranchInput(t, &m, flow.open, flow.action)
			view := m.View()
			assertShown(t, view, "enter "+flow.action, input)
			for _, gone := range []string{tab, "q quit", "switch tab", "force del", "n new"} {
				if strings.Contains(view, gone) {
					t.Errorf("%q is advertised while it types into the input", gone)
				}
			}

			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			view = m.View()
			assertShown(t, view, tab, "q quit", "switch tab", "force del", "n new")
			if strings.Contains(view, input) {
				t.Error("the help of the input stayed after it closed")
			}
		})
	}
}
