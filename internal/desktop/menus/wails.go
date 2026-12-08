package menus

import (
	"errors"
	"fmt"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Build creates the actual v3 menu tree. Text callbacks preserve the source
// Select All event and owned Quit path; framework Edit/Quit roles bypass them.
func Build(dispatch func(string)) (*application.Menu, error) {
	if dispatch == nil {
		return nil, errors.New("native menu requires actual host dispatcher")
	}
	built := application.NewMenu()
	for _, group := range Catalog() {
		submenu := built.AddSubmenu(group.Title)
		for _, entry := range group.Items {
			if entry.Separator {
				submenu.AddSeparator()
				continue
			}
			id := entry.ID
			item := submenu.Add(entry.Label).OnClick(func(*application.Context) { dispatch(id) })
			if entry.Accelerator != "" {
				item.SetAccelerator(strings.Replace(entry.Accelerator, "Cmd+", "CmdOrCtrl+", 1))
				if item.GetAccelerator() == "" {
					return nil, fmt.Errorf("native menu %s accelerator unavailable", entry.ID)
				}
			}
		}
	}
	return built, nil
}
