package shellargs

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func TestReferences(t *testing.T) {
	tests := map[string]bool{
		`echo "$@"`:                              true,
		`echo $@`:                                true,
		`echo $*`:                                true,
		`echo "$1"`:                              true,
		`echo "pre$1post"`:                       true,
		`echo $9`:                                true,
		`echo ${1}`:                              true,
		`echo ${10}`:                             true,
		`echo ${@}`:                              true,
		`echo "${*}"`:                            true,
		`echo ${1:-x}`:                           true,
		`echo ${1#'a}b'}`:                        true,
		`echo ${#1}`:                             true,
		`echo ${@:2}`:                            true,
		`echo ${!#}`:                             true,
		`echo "${NAME:-$1}"`:                     true,
		`echo "${NAME:-it's $1}"`:                true,
		`echo "'$1'"`:                            true,
		`echo $(basename "$1")`:                  true,
		`echo "$(basename "$1")"`:                true,
		"echo `basename \"$1\"`":                 true,
		"echo `basename \\$1`":                   true,
		`echo $((  $1 + 1 ))`:                    true,
		`echo $$$1`:                              true,
		`echo \\$1`:                              true,
		`echo '$1' "$1"`:                         true,
		`echo a#$1`:                              true,
		`echo $#$1`:                              true,
		`f() { echo "$1"; }; f "$@"`:             true,
		`for x; do echo "$x"; done`:              true,
		"for x\ndo echo \"$x\"\ndone":            true,
		`for x do echo "$x"; done`:               true,
		`while getopts ab o; do echo "$o"; done`: true,
		`case "$1" in a) echo a;; esac`:          true,
		"cat <<EOF\n$1\nEOF":                     true,
		"cat <<EOF\n'$1'\nEOF":                   true,
		"cat <<'EOF'\n$1\nEOF\necho $2":          true,
		"cat <<-EOF\n\tx\n\tEOF\necho $2":        true,
		`$(case x in x) echo "$1";; esac)`:       true,
		// The structure is not one of sh, and the reference is there.
		`a=(1 2); echo "$@"`: true,

		`echo '$1'`:                        false,
		`echo '$@'`:                        false,
		`awk '{print $1}'`:                 false,
		`echo "a" 'b"$1"'`:                 false,
		`echo \$1`:                         false,
		`echo "\$1"`:                       false,
		`echo \\\$1`:                       false,
		`echo $$`:                          false,
		`echo $$1`:                         false,
		`echo $#`:                          false,
		`echo ${#}`:                        false,
		`echo ${#NAME}`:                    false,
		`echo $0 ${0}`:                     false,
		`echo $? $! $-`:                    false,
		`echo $NAME1 ${NAME1} $_1`:         false,
		`echo ${NAME}@`:                    false,
		`echo $((1 + 1))`:                  false,
		`echo costs 5$`:                    false,
		`echo x # $1`:                      false,
		"# $1\necho x":                     false,
		"cat <<'EOF'\n$1\nEOF":             false,
		"cat <<\\EOF\n$1\nEOF":             false,
		"cat <<EOF\n\\$1\nEOF":             false,
		"cat <<EOF # $1\nEOF":              false,
		`echo $'it\'s $1'`:                 false,
		`f() { echo "$1"; }; f x`:          false,
		`f() ( echo "$1" ); f x`:           false,
		`for x in a b; do echo "$x"; done`: false,
		"for x\nin a b; do echo; done":     false,
		`sh -c 'echo "$1"' name`:           false,
		`a=(1 2); echo '$@'`:               false,
	}

	for command, want := range tests {
		if got := Read(command).References; got != want {
			t.Errorf("%q: references %v, want %v", command, got, want)
		}
	}
}

func TestAppended(t *testing.T) {
	tests := map[string]string{
		`npm run lint`:                      `npm run lint "$@"`,
		`npm run lint --`:                   `npm run lint -- "$@"`,
		"npm run lint\n":                    `npm run lint "$@"`,
		"\n npm run lint \t\n\n":            "\n npm run lint \"$@\"",
		"npm run \\\n  lint \\\n":           "npm run \\\n  lint \"$@\"",
		"# lint\nnpm run lint":              "# lint\nnpm run lint \"$@\"",
		`a && b`:                            `a && b "$@"`,
		"a &&\n  b":                         "a &&\n  b \"$@\"",
		`a | b`:                             `a | b "$@"`,
		`a; b`:                              `a; b "$@"`,
		`! a`:                               `! a "$@"`,
		`awk '{print $1}' file`:             `awk '{print $1}' file "$@"`,
		"awk '{\n print $1\n}' f":           "awk '{\n print $1\n}' f \"$@\"",
		`A=1 B=2 npm test`:                  `A=1 B=2 npm test "$@"`,
		`npm test > out 2>&1`:               `npm test > out 2>&1 "$@"`,
		`>out npm test`:                     `>out npm test "$@"`,
		`if a; then b; fi; c`:               `if a; then b; fi; c "$@"`,
		`if a; then b; fi && c`:             `if a; then b; fi && c "$@"`,
		`f() { echo "$1"; }; f`:             `f() { echo "$1"; }; f "$@"`,
		`echo fi`:                           `echo fi "$@"`,
		`echo "done"`:                       `echo "done" "$@"`,
		`echo }`:                            `echo } "$@"`,
		`echo a#b`:                          `echo a#b "$@"`,
		`echo ';'`:                          `echo ';' "$@"`,
		`echo \;`:                           `echo \; "$@"`,
		`echo a\ `:                          `echo a\  "$@"`,
		`echo $(date)`:                      `echo $(date) "$@"`,
		`echo $((1 << 2))`:                  `echo $((1 << 2)) "$@"`,
		`echo $((echo a); echo b)`:          `echo $((echo a); echo b) "$@"`,
		"echo `date; date`":                 "echo `date; date` \"$@\"",
		`case a in (a) x;; b|c) y; esac; z`: `case a in (a) x;; b|c) y; esac; z "$@"`,
	}

	for command, want := range tests {
		if got := Read(command); got.Appended != want {
			t.Errorf("%q: %+v, want %q", command, got, want)
		}
	}
}

func TestRefused(t *testing.T) {
	tests := map[string]string{
		`if a; then b; fi`:               "ends in 'fi'",
		"if a; then\n b\nfi\n":           "has several lines",
		`a && if b; then c; else d; fi`:  "ends in 'fi'",
		`if a; then if b; then c; fi fi`: "ends in 'fi'",
		`for x in a; do b; done`:         "ends in 'done'",
		`while a; do b; done < file`:     "ends in 'done'",
		`until a; do b; done | sort;`:    "ends in ';'",
		`case a in a) b;; esac`:          "ends in 'esac'",
		`case a in a) b;; *) c; esac`:    "ends in 'esac'",
		`{ a; }`:                         "ends in '}'",
		`(a; b)`:                         "ends in ')'",
		`(a) 2>&1`:                       "ends in ')'",
		`f() { a; }`:                     "ends in '}'",
		`function f { a; }`:              "ends in '}'",
		`a;`:                             "ends in ';'",
		"a; \n":                          "ends in ';'",
		`a &`:                            "ends in '&'",
		`a |`:                            "ends in '|'",
		`a &&`:                           "ends in '&&'",
		`a ||`:                           "ends in '||'",
		`a # why`:                        "ends in a comment",
		"a\n# why\n":                     "ends in a comment",
		"a\nb":                           "has several lines",
		"a\nb\n":                         "has several lines",
		"a;\nb":                          "has several lines",
		"a &\nb":                         "has several lines",
		"cat <<EOF\nx\nEOF\n":            "has a here-document",
		"cat <<EOF | sort\nx\nEOF\n":     "has a here-document",
		`a; X=1`:                         "ends in an assignment",
		`X=1`:                            "ends in an assignment",
		`a; > file`:                      "ends in a redirection",
		`a &> file`:                      "ends in a redirection",
		`[ -f x ]`:                       "ends in ']'",
		`a && [ -f x ]`:                  "ends in ']'",
		`[[ -f x && a < b ]]`:            "ends in ']]'",
		`eval "$X"`:                      "ends in eval, which would run the arguments as shell commands",
		`# only`:                         "ends in a comment",
		`!`:                              "has no command at its end",
	}

	for command, want := range tests {
		if got := Read(command); got.Reason != want || got.References || got.Appended != "" {
			t.Errorf("%q: %+v, want %q", command, got, want)
		}
	}

	for _, command := range []string{
		`echo 'a`, `echo "a`, `echo a\`, "echo `a", `echo $(a`, `echo ${A`, `echo $'a`,
		`if a; then b`, `fi`, `a )`, `a=(1 2)`, `(a) b`, `a >`, `f()`, `f() a`, `case a`,
		`case a of`, `[[ a`, `a ;;`, `for x in a; do b; fi`,
	} {
		if got := Read(command); !strings.Contains(got.Reason, "cannot follow") {
			t.Errorf("%q: %+v", command, got)
		}
	}
}

// What Read adds to is a command that the shell takes, whose arguments
// arrive as they are given.
func TestAppendedRuns(t *testing.T) {
	const hostile = "a b;echo RAN $(echo RAN) `echo RAN` 'q' \"d\" | & \\"

	for _, command := range []string{
		`printf '<%s>'`,
		"printf '<%s>'\n",
		"printf \\\n '<%s>' \\\n",
		`true && printf '<%s>'`,
		"true &&\n printf '<%s>'",
		`X=1 printf '<%s>'`,
		`if true; then :; fi; printf '<%s>'`,
		`f() { printf '<%s>' "$@"; }; f`,
		`case a in (a) :;; b|c) :; esac; printf '<%s>'`,
		`printf '<%s>' 2>&1`,
		"# comment\nprintf '<%s>'",
		`printf '%s' '' | printf '<%s>'`,
		`sh -c 'printf "<%s>" "$@"' name`,
	} {
		placement := Read(command)

		if placement.Appended == "" {
			t.Errorf("%q: %+v", command, placement)

			continue
		}

		var out bytes.Buffer

		err := process.Default().Run(
			t.Context(),
			process.New("", "sh", "-c", placement.Appended, "task", hostile, "", "date"),
			process.IO{Stdout: &out, Stderr: &out},
		)

		if want := "<" + hostile + "><><date>"; err != nil || out.String() != want {
			t.Errorf("%q: %v, %q, want %q", placement.Appended, err, out.String(), want)
		}
	}
}

// Every text is read without a panic and in time, and what gets arguments
// at its end still parses.
func FuzzRead(f *testing.F) {
	for _, seed := range []string{
		`echo "$1" '$2' \$3 # $4`, "cat <<EOF\n$1\nEOF\n", `case a in a) b;; esac`,
		"f() { echo \"${1:-`date`}\"; }; f $((1 + (2)))", `for x; do [ a ] && { b; }; done`,
		`a=(1 2) <(x) &> y ;; |& $'\'' ${`, "if a\nthen b\nelse c\nfi 2>&1",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, command string) {
		placement := Read(command)

		if placement.Appended == "" || strings.ContainsRune(command, 0) {
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)

		defer cancel()

		parses := func(text string) bool {
			return process.Default().Run(
				ctx, process.New("", "sh", "-n", "-c", text), process.IO{},
			) == nil
		}

		if parses(command) && !parses(placement.Appended) {
			t.Errorf("%q does not parse with arguments", command)
		}
	})
}
