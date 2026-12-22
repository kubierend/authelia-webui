package authelia

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// AccessRule is one entry of access_control.rules. Subjects are "group:name" or "user:name";
// an entry like "group:a & user:b" means both must match (a nested list in Authelia).
// Keys the UI does not edit (networks, resources, methods, domain_regex, query) stay in Extra.
type AccessRule struct {
	Domains  []string       `json:"domains"`
	Subjects []string       `json:"subjects"`
	Policy   string         `json:"policy"`
	Extra    map[string]any `json:"extra,omitempty"`
}

type AccessControl struct {
	DefaultPolicy string       `json:"defaultPolicy"`
	Rules         []AccessRule `json:"rules"`
}

// Group is derived from the files: members come from users_database.yml, domains from
// access_control rules that name the group, clients from OIDC authorization policies.
type Group struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Domains []string `json:"domains"`
	Clients []string `json:"clients"`
}

type SaveGroupRequest struct {
	Members []string `json:"members"`
}

var (
	policies      = map[string]bool{"bypass": true, "one_factor": true, "two_factor": true, "deny": true}
	groupNameRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	subjectRe     = regexp.MustCompile(`^(group|user|oauth2:client):[^\s&]+$`)
	knownRuleKeys = map[string]bool{"domain": true, "subject": true, "policy": true}
)

const managedPolicyPrefix = "webui_"

// managedPolicyName is the OIDC authorization policy the UI owns for a client with allowed groups.
func managedPolicyName(clientID string) string {
	return managedPolicyPrefix + strings.ToLower(regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(clientID, "_"))
}

// ---------------------------------------------------------------- access_control

func (s *Store) GetAccessControl() (AccessControl, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := readYAML(s.configFile, defaultConfigRoot)
	if err != nil {
		return AccessControl{}, err
	}
	return readAccessControl(root), nil
}

func readAccessControl(root *yaml.Node) AccessControl {
	ac := AccessControl{DefaultPolicy: "deny", Rules: []AccessRule{}}
	node := getMappingPath(root, "access_control")
	if node == nil {
		return ac
	}
	if value := stringValue(node, "default_policy"); value != "" {
		ac.DefaultPolicy = value
	}
	rules := mappingValue(node, "rules")
	if rules == nil || rules.Kind != yaml.SequenceNode {
		return ac
	}
	for _, item := range rules.Content {
		rule := AccessRule{
			Domains:  scalarOrList(mappingValue(item, "domain")),
			Subjects: subjectsOf(mappingValue(item, "subject")),
			Policy:   stringValue(item, "policy"),
		}
		for i := 0; i+1 < len(item.Content); i += 2 {
			key := item.Content[i].Value
			if !knownRuleKeys[key] {
				if rule.Extra == nil {
					rule.Extra = map[string]any{}
				}
				rule.Extra[key] = nodeToAny(item.Content[i+1])
			}
		}
		ac.Rules = append(ac.Rules, rule)
	}
	return ac
}

func (s *Store) UpdateAccessControl(ac AccessControl) (AccessControl, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ac.DefaultPolicy = strings.TrimSpace(ac.DefaultPolicy)
	if !policies[ac.DefaultPolicy] {
		return AccessControl{}, fmt.Errorf("default policy %q is invalid (required: bypass, one_factor, two_factor or deny)", ac.DefaultPolicy)
	}
	rulesNode := &yaml.Node{Kind: yaml.SequenceNode}
	for index, rule := range ac.Rules {
		rule.Domains = cleanList(rule.Domains)
		rule.Subjects = cleanSubjects(rule.Subjects)
		rule.Policy = strings.TrimSpace(rule.Policy)
		position := index + 1
		if !policies[rule.Policy] {
			return AccessControl{}, fmt.Errorf("rule %d: policy %q is invalid", position, rule.Policy)
		}
		if len(rule.Domains) == 0 && rule.Extra["domain_regex"] == nil {
			return AccessControl{}, fmt.Errorf("rule %d: a domain is required", position)
		}
		if rule.Policy == "bypass" && len(rule.Subjects) > 0 {
			return AccessControl{}, fmt.Errorf("rule %d: bypass rules cannot have groups or users", position)
		}
		for _, subject := range rule.Subjects {
			for _, part := range strings.Split(subject, "&") {
				if !subjectRe.MatchString(strings.TrimSpace(part)) {
					return AccessControl{}, fmt.Errorf("rule %d: subject %q must look like group:name or user:name", position, part)
				}
			}
		}
		node := &yaml.Node{Kind: yaml.MappingNode}
		if len(rule.Domains) == 1 {
			appendMapping(node, "domain", scalarNode(rule.Domains[0]))
		} else if len(rule.Domains) > 1 {
			appendMapping(node, "domain", stringSequenceNode(rule.Domains))
		}
		if len(rule.Subjects) > 0 {
			appendMapping(node, "subject", subjectsNode(rule.Subjects))
		}
		appendMapping(node, "policy", scalarNode(rule.Policy))
		keys := make([]string, 0, len(rule.Extra))
		for key := range rule.Extra {
			if !knownRuleKeys[key] && rule.Extra[key] != nil {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			appendMapping(node, key, anyNode(rule.Extra[key]))
		}
		rulesNode.Content = append(rulesNode.Content, node)
	}

	root, err := readYAML(s.configFile, defaultConfigRoot)
	if err != nil {
		return AccessControl{}, err
	}
	node := ensureMappingPath(root, "access_control")
	setMappingValue(node, "default_policy", scalarNode(ac.DefaultPolicy))
	if len(rulesNode.Content) == 0 {
		deleteMappingValue(node, "rules")
	} else {
		setMappingValue(node, "rules", rulesNode)
	}
	if err := writeYAML(s.configFile, root); err != nil {
		return AccessControl{}, err
	}
	return readAccessControl(root), nil
}

// ---------------------------------------------------------------- groups

func (s *Store) ListGroups() ([]Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	usersRoot, err := readYAML(s.usersFile, defaultUsersRoot)
	if err != nil {
		return nil, err
	}
	configRoot, err := readYAML(s.configFile, defaultConfigRoot)
	if err != nil {
		return nil, err
	}
	groups := map[string]*Group{}
	get := func(name string) *Group {
		if groups[name] == nil {
			groups[name] = &Group{Name: name, Members: []string{}, Domains: []string{}, Clients: []string{}}
		}
		return groups[name]
	}
	if users := getMappingPath(usersRoot, "users"); users != nil && users.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(users.Content); i += 2 {
			for _, name := range stringSliceValue(users.Content[i+1], "groups") {
				group := get(name)
				group.Members = append(group.Members, users.Content[i].Value)
			}
		}
	}
	for _, rule := range readAccessControl(configRoot).Rules {
		for _, name := range groupsIn(rule.Subjects) {
			group := get(name)
			group.Domains = append(group.Domains, rule.Domains...)
		}
	}
	for client, names := range clientGroups(configRoot) {
		for _, name := range names {
			group := get(name)
			group.Clients = append(group.Clients, client)
		}
	}

	result := make([]Group, 0, len(groups))
	for _, group := range groups {
		group.Members = cleanList(group.Members)
		group.Domains = cleanList(group.Domains)
		group.Clients = cleanList(group.Clients)
		sort.Strings(group.Members)
		sort.Strings(group.Clients)
		result = append(result, *group)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

// SaveGroup sets the members of a group (creating it if needed) by editing the users' group lists.
func (s *Store) SaveGroup(name string, req SaveGroupRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	name = strings.TrimSpace(name)
	if !groupNameRe.MatchString(name) {
		return errors.New("group name is required (letters, digits, dot, dash, underscore)")
	}
	members := map[string]bool{}
	for _, member := range cleanList(req.Members) {
		members[member] = true
	}
	root, err := readYAML(s.usersFile, defaultUsersRoot)
	if err != nil {
		return err
	}
	users := ensureMappingPath(root, "users")
	for member := range members {
		if mappingValue(users, member) == nil {
			return fmt.Errorf("user %q not found", member)
		}
	}
	for i := 0; i+1 < len(users.Content); i += 2 {
		setUserGroup(users.Content[i+1], name, members[users.Content[i].Value])
	}
	return writeYAML(s.usersFile, root)
}

// DeleteGroup removes a group from all users. It refuses while rules or clients still name it,
// because deleting the subject of a rule would widen it to everyone.
func (s *Store) DeleteGroup(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("group name is required")
	}
	configRoot, err := readYAML(s.configFile, defaultConfigRoot)
	if err != nil {
		return err
	}
	var users []string
	for index, rule := range readAccessControl(configRoot).Rules {
		for _, group := range groupsIn(rule.Subjects) {
			if group == name {
				users = append(users, fmt.Sprintf("access rule %d", index+1))
			}
		}
	}
	for client, groups := range clientGroups(configRoot) {
		for _, group := range groups {
			if group == name {
				users = append(users, "client "+client)
			}
		}
	}
	if len(users) > 0 {
		sort.Strings(users)
		return fmt.Errorf("group %q is still used by %s; remove it there first", name, strings.Join(users, ", "))
	}
	root, err := readYAML(s.usersFile, defaultUsersRoot)
	if err != nil {
		return err
	}
	users2 := ensureMappingPath(root, "users")
	for i := 0; i+1 < len(users2.Content); i += 2 {
		setUserGroup(users2.Content[i+1], name, false)
	}
	return writeYAML(s.usersFile, root)
}

func setUserGroup(user *yaml.Node, group string, member bool) {
	current := stringSliceValue(user, "groups")
	next := make([]string, 0, len(current)+1)
	for _, item := range current {
		if item != group {
			next = append(next, item)
		}
	}
	if member {
		next = append(next, group)
	}
	if len(next) != len(current) || member != contains(current, group) {
		setMappingValue(user, "groups", stringSequenceNode(next))
	}
}

// ---------------------------------------------------------------- OIDC authorization policies

// clientGroups maps each OIDC client to the groups its authorization policy allows.
func clientGroups(root *yaml.Node) map[string][]string {
	out := map[string][]string{}
	clients := getMappingPath(root, "identity_providers", "oidc", "clients")
	if clients == nil || clients.Kind != yaml.SequenceNode {
		return out
	}
	for _, item := range clients.Content {
		policy := stringValue(item, "authorization_policy")
		if node := customPolicy(root, policy); node != nil {
			_, groups := policyGroups(node)
			if len(groups) > 0 {
				out[stringValue(item, "client_id")] = groups
			}
		}
	}
	return out
}

func customPolicy(root *yaml.Node, name string) *yaml.Node {
	if name == "" || policies[name] {
		return nil
	}
	return mappingValue(getMappingPath(root, "identity_providers", "oidc", "authorization_policies"), name)
}

// policyGroups returns the level (one_factor/two_factor) and the groups allowed by a custom policy.
func policyGroups(node *yaml.Node) (string, []string) {
	level := ""
	groups := []string{}
	rules := mappingValue(node, "rules")
	if rules == nil || rules.Kind != yaml.SequenceNode {
		return level, groups
	}
	for _, rule := range rules.Content {
		policy := stringValue(rule, "policy")
		if policy == "deny" {
			continue
		}
		if level == "" {
			level = policy
		}
		groups = append(groups, groupsIn(subjectsOf(mappingValue(rule, "subject")))...)
	}
	return level, cleanList(groups)
}

// applyClientGroups writes or removes the UI-owned policy for a client and returns the
// authorization_policy value to store on the client.
func applyClientGroups(root *yaml.Node, client Client) (string, error) {
	name := managedPolicyName(client.ClientID)
	groups := cleanList(client.AllowedGroups)
	if len(groups) == 0 {
		if node := getMappingPath(root, "identity_providers", "oidc", "authorization_policies"); node != nil {
			deleteMappingValue(node, name)
			if len(node.Content) == 0 {
				deleteMappingValue(getMappingPath(root, "identity_providers", "oidc"), "authorization_policies")
			}
		}
		return client.AuthorizationPolicy, nil
	}
	level := client.AuthorizationPolicy
	if level != "one_factor" && level != "two_factor" {
		return "", errors.New("allowed groups need the policy one_factor or two_factor")
	}
	subjects := make([]string, 0, len(groups))
	for _, group := range groups {
		if !groupNameRe.MatchString(group) {
			return "", fmt.Errorf("group name %q is invalid", group)
		}
		subjects = append(subjects, "group:"+group)
	}
	policy := mappingNode(
		"default_policy", scalarNode("deny"),
		"rules", &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{
			mappingNode("policy", scalarNode(level), "subject", stringSequenceNode(subjects)),
		}},
	)
	setMappingValue(ensureMappingPath(root, "identity_providers", "oidc", "authorization_policies"), name, policy)
	return name, nil
}

// ---------------------------------------------------------------- helpers

func scalarOrList(node *yaml.Node) []string {
	if node == nil {
		return []string{}
	}
	if node.Kind == yaml.ScalarNode {
		return cleanList([]string{node.Value})
	}
	out := []string{}
	for _, item := range node.Content {
		if item.Kind == yaml.ScalarNode {
			out = append(out, item.Value)
		}
	}
	return out
}

// subjectsOf reads 'x', ['x', 'y'] and [['x', 'y'], 'z'] (inner lists are AND).
func subjectsOf(node *yaml.Node) []string {
	if node == nil {
		return []string{}
	}
	if node.Kind == yaml.ScalarNode {
		return cleanList([]string{node.Value})
	}
	out := []string{}
	for _, item := range node.Content {
		if item.Kind == yaml.SequenceNode {
			out = append(out, strings.Join(scalarOrList(item), " & "))
		} else {
			out = append(out, item.Value)
		}
	}
	return out
}

func subjectsNode(subjects []string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.SequenceNode}
	for _, subject := range subjects {
		parts := []string{}
		for _, part := range strings.Split(subject, "&") {
			if part = strings.TrimSpace(part); part != "" {
				parts = append(parts, part)
			}
		}
		if len(parts) == 1 {
			node.Content = append(node.Content, scalarNode(parts[0]))
		} else {
			node.Content = append(node.Content, stringSequenceNode(parts))
		}
	}
	return node
}

func cleanSubjects(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

// groupsIn lists the groups named in subjects (also inside AND combinations).
func groupsIn(subjects []string) []string {
	out := []string{}
	for _, subject := range subjects {
		for _, part := range strings.Split(subject, "&") {
			if name, ok := strings.CutPrefix(strings.TrimSpace(part), "group:"); ok {
				out = append(out, name)
			}
		}
	}
	return out
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}
