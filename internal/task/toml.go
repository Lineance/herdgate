package task

import (
	"os"
	"path/filepath"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/Lineance/herdgate/internal/model"
)

// ParseTaskToml parses <dir>/task.toml. A missing file is not an error: every
// field keeps its zero value (call Defaults to fill them). A malformed file
// returns an error; callers fall back to defaults per spec §7.
func ParseTaskToml(dir string) (model.TaskToml, error) {
	var t model.TaskToml
	b, err := os.ReadFile(filepath.Join(dir, "task.toml"))
	if os.IsNotExist(err) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	if err := toml.Unmarshal(b, &t); err != nil {
		return model.TaskToml{}, err
	}
	return t, nil
}
