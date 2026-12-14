package workload

import (
	"slices"
	"testing"
)

func TestTakeInstance(t *testing.T) {
	for _, test := range []struct {
		args  []string
		index int
		rest  []string
		fails bool
	}{
		{nil, 0, nil, false},
		{[]string{"2", "sh"}, 2, []string{"sh"}, false},
		{[]string{"-c", "1"}, 0, []string{"-c", "1"}, false},
		{[]string{"1a"}, 0, []string{"1a"}, false},
		{[]string{"99999999999"}, 0, nil, true},
	} {
		index, rest, err := TakeInstance(test.args)

		if index != test.index || !slices.Equal(rest, test.rest) || (err != nil) != test.fails {
			t.Errorf("TakeInstance(%q) = %d, %q, %v", test.args, index, rest, err)
		}
	}
}

func TestContainerCopyArgs(t *testing.T) {
	for _, test := range []struct {
		operation  string
		paths      []string
		kubernetes bool
		want       []string
	}{
		{"copy-to", []string{"a.txt", "/tmp/a"}, true, []string{"a.txt", "pod:/tmp/a"}},
		{"copy-from", []string{"/tmp/a", "a.txt"}, true, []string{"pod:/tmp/a", "a.txt"}},
		// A colon would make docker read the local path as a container.
		{"copy-to", []string{"a:b", "/tmp"}, false, []string{"./a:b", "pod:/tmp"}},
		{"copy-to", []string{"/x/a:b", "/tmp"}, false, []string{"/x/a:b", "pod:/tmp"}},
		{"copy-to", []string{"a:b", "/tmp"}, true, nil},
	} {
		got, err := ContainerCopyArgs(test.operation, "pod", test.paths, test.kubernetes)

		if !slices.Equal(got, test.want) || (err != nil) != (test.want == nil) {
			t.Errorf(
				"ContainerCopyArgs(%s, %q, %v) = %q, %v",
				test.operation,
				test.paths,
				test.kubernetes,
				got,
				err,
			)
		}
	}
}

func TestParseTCPPort(t *testing.T) {
	for value, want := range map[string]string{"5432": "5432", "05432": "5432", "0": "", "65536": "", "x": ""} {
		got, err := ParseTCPPort(value)

		if got != want || (err != nil) != (want == "") {
			t.Errorf("ParseTCPPort(%q) = %q, %v", value, got, err)
		}
	}
}
