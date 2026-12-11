package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// The operator's configuration file holds the settings an operator gives every daemon it
// runs, as a JSON object, with retention the first (D-364, a daemon keeps of each room only
// the newest history its operator's configuration file allows). Every daemon looks for it,
// and a daemon follows what it says and never whether it is hosted (D-365, a daemon's
// behavior never depends on whether it is hosted).
const operatorConfigPath = "/etc/cogmer/config.json"

// minRetention is the smallest retention a file may set. A smaller one is taken for a mistake,
// since a deletion cannot be undone.
const minRetention = 1_000_000

// operatorConfig is what the file says, as far as this daemon reads it.
type operatorConfig struct {
	// Retention is the bytes of each room's newest turns to keep, or 0 to keep everything.
	Retention int64
	// RetentionText is the setting as the file wrote it, which the page shows.
	RetentionText string
}

// readOperatorConfig reads the file at path. A file that is missing is no configuration and no
// error. Any problem with the file, or with one setting, leaves that setting unset and is said in
// the problems returned, and a setting this daemon does not know is named there and ignored.
func readOperatorConfig(path string) (operatorConfig, []string) {
	var cfg operatorConfig
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, []string{fmt.Sprintf("%s could not be read, so every room is kept whole: %v", path, err)}
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(raw, &settings); err != nil || settings == nil {
		return cfg, []string{fmt.Sprintf("%s is not a JSON object, so every room is kept whole", path)}
	}
	var problems, unknown []string
	for name, value := range settings {
		switch name {
		case "retention":
			n, text, err := parseRetention(value)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s sets retention to %s, which %v, so every room is kept whole", path, value, err))
				continue
			}
			cfg.Retention, cfg.RetentionText = n, text
		default:
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		problems = append(problems, fmt.Sprintf("%s sets %s, which this daemon does not know and ignores", path, strings.Join(unknown, ", ")))
	}
	return cfg, problems
}

// parseRetention reads a size: a whole number of bytes, or a string of one followed by KB, MB or
// GB, as powers of 1,000.
func parseRetention(value json.RawMessage) (int64, string, error) {
	var text string
	if json.Unmarshal(value, &text) != nil {
		var n json.Number
		if err := json.Unmarshal(value, &n); err != nil {
			return 0, "", errors.New("is neither a number nor a string")
		}
		text = n.String()
	}
	s := strings.ToUpper(strings.TrimSpace(text))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"GB", 1_000_000_000}, {"MB", 1_000_000}, {"KB", 1_000}, {"B", 1}} {
		if strings.HasSuffix(s, u.suffix) {
			s, mult = strings.TrimSpace(strings.TrimSuffix(s, u.suffix)), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || n > (1<<62)/mult {
		return 0, "", errors.New("is not a size such as \"64MB\"")
	}
	if n*mult < minRetention {
		return 0, "", errors.New("is less than 1MB")
	}
	return n * mult, strings.TrimSpace(text), nil
}

// operatorSettings reads the file and logs what is wrong with it once for each version of it.
type operatorSettings struct {
	mu     sync.Mutex
	logged string
	// loggedAddress is the operator's address file as it read when its fault was last logged.
	loggedAddress string
}

// configFile is the operator's configuration file, which a test points elsewhere.
func (d *Daemon) configFile() string {
	if d.configPath != "" {
		return d.configPath
	}
	return operatorConfigPath
}

// operatorConfig reads the operator's configuration file as it now is.
func (d *Daemon) operatorConfig() operatorConfig {
	path := d.configFile()
	cfg, problems := readOperatorConfig(path)
	said := strings.Join(problems, "\n")
	d.opSettings.mu.Lock()
	fresh := said != d.opSettings.logged
	d.opSettings.logged = said
	d.opSettings.mu.Unlock()
	if fresh {
		for _, p := range problems {
			log.Printf("config: %s", p)
		}
	}
	return cfg
}
