package codebox

import "testing"

func TestManagedVMName(t *testing.T) {
	if got := ManagedVMName("myproj-deadbeef"); got != "opencode-myproj-deadbeef" {
		t.Fatalf("ManagedVMName = %q, want %q", got, "opencode-myproj-deadbeef")
	}
}

func TestIsManagedVM(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"opencode-myproj-deadbeef", true},
		{"opencode-", true},
		{"default", false},
		{"other-opencode-vm", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsManagedVM(c.name); got != c.want {
			t.Errorf("IsManagedVM(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}
