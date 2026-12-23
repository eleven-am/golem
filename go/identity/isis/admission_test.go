package isis

import (
	"errors"
	"testing"
)

func TestAdmitAppliesMachineGroupAndScopeRules(t *testing.T) {
	api := Surface{Name: "api", SessionAccess: AccessReadWrite}
	mcp := Surface{Name: "mcp", ReadScope: "app.read", WriteScope: "app.write"}
	admission := Admission{RequiredGroup: "members", Roles: []GroupRole{{Group: "admins", Role: "admin"}, {Group: "members", Role: "member"}}, DefaultRole: "guest"}
	person := Identity{Subject: "u1", Session: true, Groups: []string{"members", "admins"}, GroupsStated: true}

	cases := []struct {
		name       string
		admission  Admission
		identity   Identity
		surface    Surface
		denied     bool
		access     Access
		role       string
		roleStated bool
	}{
		{name: "session person gets session access and the first matching role", admission: admission, identity: person, surface: api, access: AccessReadWrite, role: "admin", roleStated: true},
		{name: "session credentials are refused where SessionAccess is none", admission: admission, identity: person, surface: mcp, denied: true},
		{name: "a caller outside the required group is refused", admission: admission, identity: Identity{Session: true, Groups: []string{"others"}, GroupsStated: true}, surface: api, denied: true},
		{name: "unstated groups fail a required group", admission: admission, identity: Identity{Session: true}, surface: api, denied: true},
		{name: "unstated groups leave the role unknown", admission: Admission{DefaultRole: "guest"}, identity: Identity{Session: true}, surface: api, access: AccessReadWrite},
		{name: "stated groups without a match get the default role", admission: Admission{DefaultRole: "guest"}, identity: Identity{Session: true, GroupsStated: true}, surface: api, access: AccessReadWrite, role: "guest", roleStated: true},
		{name: "machines are refused by default", admission: Admission{}, identity: Identity{Machine: true, Scopes: []string{"app.write"}}, surface: mcp, denied: true},
		{name: "admitted machines follow scopes", admission: Admission{AllowMachines: true}, identity: Identity{Machine: true, Scopes: []string{"app.write"}}, surface: mcp, access: AccessReadWrite},
		{name: "a read scope grants reads only", admission: Admission{}, identity: Identity{Scopes: []string{"app.read"}}, surface: mcp, access: AccessRead},
		{name: "a token without the surface's scopes is refused", admission: Admission{}, identity: Identity{Scopes: []string{"other"}}, surface: mcp, denied: true},
		{name: "a surface without scopes admits any token for writes", admission: Admission{}, identity: Identity{}, surface: Surface{Name: "open"}, access: AccessReadWrite},
		{name: "a read scope alone grants writes when the surface sets no write scope", admission: Admission{}, identity: Identity{Scopes: []string{"app.read"}}, surface: Surface{Name: "reads", ReadScope: "app.read"}, access: AccessReadWrite},
		{name: "a surface with only a write scope lets any token read", admission: Admission{}, identity: Identity{}, surface: Surface{Name: "writes", WriteScope: "app.write"}, access: AccessRead},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			decision, err := test.admission.Admit(test.identity, test.surface)
			if test.denied {
				if !errors.Is(err, ErrDenied) {
					t.Fatalf("expected ErrDenied, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !decision.Authenticated || decision.Access != test.access || decision.Role != test.role || decision.RoleStated != test.roleStated {
				t.Fatalf("decision %+v, want access %v role %q stated %v", decision, test.access, test.role, test.roleStated)
			}
		})
	}
}
