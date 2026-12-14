package bridge

import (
	"bufio"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// The zone keeps its Ansible inventories and site.yml in ./ansible-playbooks.
const zonePlaybooks = "ansible-playbooks"

// zoneApplyAnsible runs the zone playbooks against an inventory and hosts the
// user selects.
func (step nativeStep) zoneApplyAnsible() error {
	if err := step.require("taito_host_uname"); err != nil {
		return err
	}

	if !step.confirmed("Apply changes by running ansible scripts", defaultYes) {
		return nil
	}

	options := strings.Fields(step.getenv("ansible_options"))

	step.println("Inventories:")

	entries, err := os.ReadDir(zonePlaybooks)

	if err != nil {
		return err
	}

	for _, entry := range entries {
		if !entry.IsDir() && !strings.Contains(entry.Name(), ".") {
			step.println(entry.Name())
		}
	}

	step.println("", "Select inventory:")
	inventory := step.readLine()

	if inventory != "" {
		options = append(options, "-i", inventory)
	}

	step.println("", "Groups and hosts in ansible inventory:")

	groups, hosts := inventoryEntries(filepath.Join(zonePlaybooks, inventory))
	step.println(strings.Join(groups, " "))
	step.println(hosts...)
	step.println("", "Enter limit for ansible (e.g. group or hostname) or leave empty to run",
		"all in inventory '"+inventory+"':")

	if limit := step.readLine(); limit != "" {
		options = append(options, "--limit", limit)
	}

	password := step.confirmed("Log in with password", defaultNo)

	if password {
		options = append(options, "--ask-pass")

		step.println("Enter SSH username or leave empty to use the default:")

		if username := step.readLine(); username != "" {
			options = append(options, "-u", username)
		}
	}

	var environment []string

	home := step.getenv("HOME")

	if sshConfig := filepath.Join(home, ".ssh", "config.taito"); fileExists(sshConfig) {
		config := filepath.Join(zonePlaybooks, "taito-ansible.cfg")

		if err := os.WriteFile(
			config,
			[]byte("[ssh_connection]\nssh_args = -F"+sshConfig+"\n"),
			0o600,
		); err != nil {
			return err
		}

		defer os.Remove(config)

		absolute, err := filepath.Abs(config)

		if err != nil {
			return err
		}

		environment = append(environment, "ANSIBLE_CONFIG="+absolute)
	}

	key := ""

	if !password {
		// Adding the key first stops parallel runs from each asking for its
		// passphrase.
		step.println("Enter SSH key name or leave empty to use the default [id_ed25519]:")
		key = filepath.Join(home, ".ssh", cmp.Or(step.readLine(), "id_ed25519"))
	}

	playbook := slices.Concat(
		[]string{"ansible-playbook"},
		options,
		[]string{"--ask-vault-pass", "site.yml"},
	)

	return step.runWithKey(
		environment,
		key,
		playbook,
		"",
		"Executing ansible playbooks...",
		"NOTE: Just enter a random password if you do not have any encrypted files yet.",
	)
}

// inventoryEntries returns the groups and the sorted, unique host lines of an
// Ansible inventory.
func inventoryEntries(path string) ([]string, []string) {
	file, err := os.Open(path)

	if err != nil {
		return nil, nil
	}

	defer file.Close()

	var groups, hosts []string

	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := scanner.Text()

		switch {
		case strings.HasPrefix(line, "["):
			groups = append(groups, strings.NewReplacer("[", "", "]", "").Replace(line))
		case line != "" && line[0] >= 'a' && line[0] <= 'z':
			hosts = append(hosts, line)
		}
	}

	slices.Sort(hosts)

	return groups, slices.Compact(hosts)
}

// runWithKey adds key, when given, and runs command in the playbook
// directory. Without an agent, both run under a new ssh-agent. A key that
// cannot be added does not stop the command, as before.
func (step nativeStep) runWithKey(
	environment []string,
	key string,
	command []string,
	notes ...string,
) error {
	if step.getenv("SSH_AUTH_SOCK") != "" {
		if key != "" {
			if err := step.tolerated(
				step.run(process.New(zonePlaybooks, "ssh-add", key)),
			); err != nil {
				return err
			}
		}

		step.println(notes...)

		run := process.New(zonePlaybooks, command...)
		run.Environment = environment

		return step.run(run)
	}

	step.println(notes...)

	script := `if [ -n "$1" ]; then ssh-add "$1"; fi; shift; exec "$@"`
	run, _ := withSSHAgent(
		step.getenv,
		process.New(zonePlaybooks, "/bin/sh", "-c", script, "--", key).With(command...),
	)
	run.Environment = environment

	return step.run(run)
}

func (step nativeStep) zoneDestroyServers() error {
	step.pause("Delete servers manually. Press enter when done.")
	return nil
}
