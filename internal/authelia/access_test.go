package authelia

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const accessUsers = `users:
  alice:
    disabled: false
    displayname: Alice
    password: "$argon2id$hash"
    email: alice@example.com
    groups:
      - admins
  bob:
    disabled: false
    displayname: Bob
    password: "$argon2id$hash"
    email: bob@example.com
    groups: [game]
`

const accessConfig = `# keep me
access_control:
  default_policy: two_factor
  networks:
    - name: internal
      networks: ['10.0.0.0/8']
  rules:
    - domain: 'public.example.com'
      policy: bypass
    - domain: ['a.example.com', 'b.example.com']
      subject: [['group:admins', 'user:alice'], 'group:game']
      policy: two_factor
      networks: [internal]
identity_providers:
  oidc:
    clients:
      - client_id: app
        client_name: App
        public: false
        redirect_uris: ['https://app.example.com/cb']
        scopes: [openid]
        authorization_policy: two_factor
        consent_mode: implicit
        client_secret: '$pbkdf2-sha512$digest'
`

func newAccessStore(t *testing.T) (*Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	users := filepath.Join(dir, "users_database.yml")
	config := filepath.Join(dir, "configuration.yml")
	if err := os.WriteFile(users, []byte(accessUsers), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(accessConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return NewStore(users, config, fakeSecretGenerator{}), users, config
}

func TestAccessControlRoundTrip(t *testing.T) {
	store, _, config := newAccessStore(t)
	ac, err := store.GetAccessControl()
	if err != nil {
		t.Fatal(err)
	}
	if ac.DefaultPolicy != "two_factor" || len(ac.Rules) != 2 {
		t.Fatalf("unexpected access control: %+v", ac)
	}
	rule := ac.Rules[1]
	if strings.Join(rule.Domains, ",") != "a.example.com,b.example.com" {
		t.Fatalf("domains: %v", rule.Domains)
	}
	if strings.Join(rule.Subjects, ",") != "group:admins & user:alice,group:game" {
		t.Fatalf("subjects: %v", rule.Subjects)
	}
	if rule.Extra["networks"] == nil {
		t.Fatalf("networks should be kept in extra: %+v", rule.Extra)
	}

	ac.DefaultPolicy = "deny"
	ac.Rules = append(ac.Rules, AccessRule{Domains: []string{"c.example.com"}, Subjects: []string{"group:admins"}, Policy: "one_factor"})
	if _, err := store.UpdateAccessControl(ac); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(config)
	out := string(data)
	for _, want := range []string{"default_policy: deny", "c.example.com", "- name: internal", "# keep me", "- - group:admins", "client_id: app"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in:\n%s", want, out)
		}
	}
	again, _ := store.GetAccessControl()
	if len(again.Rules) != 3 || again.Rules[1].Extra["networks"] == nil {
		t.Fatalf("round trip lost data: %+v", again)
	}
}

func TestAccessControlValidation(t *testing.T) {
	store, _, _ := newAccessStore(t)
	cases := []AccessControl{
		{DefaultPolicy: "maybe"},
		{DefaultPolicy: "deny", Rules: []AccessRule{{Policy: "two_factor"}}},
		{DefaultPolicy: "deny", Rules: []AccessRule{{Domains: []string{"x"}, Subjects: []string{"group:a"}, Policy: "bypass"}}},
		{DefaultPolicy: "deny", Rules: []AccessRule{{Domains: []string{"x"}, Subjects: []string{"admins"}, Policy: "two_factor"}}},
	}
	for index, ac := range cases {
		if _, err := store.UpdateAccessControl(ac); err == nil {
			t.Fatalf("case %d: expected an error", index)
		}
	}
}

func TestGroupsMembershipAndDelete(t *testing.T) {
	store, users, _ := newAccessStore(t)
	groups, err := store.ListGroups()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Group{}
	for _, group := range groups {
		byName[group.Name] = group
	}
	if strings.Join(byName["admins"].Members, ",") != "alice" || len(byName["game"].Domains) != 2 {
		t.Fatalf("unexpected groups: %+v", groups)
	}

	if err := store.SaveGroup("family", SaveGroupRequest{Members: []string{"alice", "bob"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveGroup("game", SaveGroupRequest{Members: []string{"alice"}}); err != nil {
		t.Fatal(err)
	}
	list, _ := store.ListUsers()
	got := map[string]string{}
	for _, user := range list {
		got[user.Username] = strings.Join(user.Groups, ",")
	}
	if got["alice"] != "admins,family,game" || got["bob"] != "family" {
		t.Fatalf("memberships: %v", got)
	}
	if err := store.SaveGroup("x", SaveGroupRequest{Members: []string{"nobody"}}); err == nil {
		t.Fatal("expected unknown user error")
	}

	if err := store.DeleteGroup("game"); err == nil || !strings.Contains(err.Error(), "access rule 2") {
		t.Fatalf("deleting a group used by a rule must fail, got %v", err)
	}
	if err := store.DeleteGroup("family"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(users)
	if strings.Contains(string(data), "family") {
		t.Fatalf("family should be gone:\n%s", data)
	}
}

func TestClientAllowedGroups(t *testing.T) {
	store, _, config := newAccessStore(t)
	clients, _ := store.ListClients()
	client := clients[0]
	client.AllowedGroups = []string{"admins"}
	if _, err := store.UpdateClient("app", client); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(config)
	out := string(data)
	for _, want := range []string{"authorization_policy: webui_app", "webui_app:", "default_policy: deny", "group:admins", "consent_mode: implicit"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in:\n%s", want, out)
		}
	}
	clients, _ = store.ListClients()
	if clients[0].AuthorizationPolicy != "two_factor" || strings.Join(clients[0].AllowedGroups, ",") != "admins" {
		t.Fatalf("client not read back: %+v", clients[0])
	}
	groups, _ := store.ListGroups()
	for _, group := range groups {
		if group.Name == "admins" && strings.Join(group.Clients, ",") != "app" {
			t.Fatalf("admins should list client app: %+v", group)
		}
	}
	if err := store.DeleteGroup("admins"); err == nil {
		t.Fatal("deleting a group used by a client must fail")
	}

	clients[0].AllowedGroups = nil
	if _, err := store.UpdateClient("app", clients[0]); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(config)
	if strings.Contains(string(data), "webui_app") {
		t.Fatalf("policy should be removed:\n%s", data)
	}
}
