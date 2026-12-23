package can

// rules.go: the rules of can.yml, as the server reads them at its start.

//go:generate go run ./gen/docs

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"

	"nighttroop.t1d.nz/utils/consts"
)

//go:embed can.yml
var yml []byte

// TheRules are the rules of the server, from can.yml
var TheRules = MustLoad(yml)

// Rules are each rule on what an identity can do, as can.yml gives them
type Rules struct {
	SiteRoles    map[string]string `yaml:"site_roles"`
	ControlRoles map[string]string `yaml:"control_roles"`
	Site         map[string]*Check `yaml:"site"`
	Control      map[string]*Check `yaml:"control"`
	Stores       map[string]*Group `yaml:"stores"`
	Nightscout   struct {
		Roles   map[string][]string `yaml:"roles"`
		Clients map[string][]string `yaml:"clients"`
	} `yaml:"nightscout"`
	ClientRoles map[string]consts.IdentityRole `yaml:"client_roles"`
}

// Check is one thing an identity can do or not: what it is, and the roles that can. asked is whether Go asks for it.
type Check struct {
	Description string   `yaml:"description"`
	Roles       []string `yaml:"roles"`
	asked       bool
}

// Group is a group of stores of the site API, with the roles that read them and the roles that change them. The
// group with no stores is each store in no other group.
type Group struct {
	Description string   `yaml:"description"`
	Stores      []string `yaml:"stores"`
	Read        []string `yaml:"read"`
	Change      []string `yaml:"change"`
}

// Load reads the rules from YAML. It is an error if a rule names a role that the file does not have, a check or a
// group does not say what it is, a store is in two groups, or the groups do not have one with no stores.
func Load(yml []byte) (*Rules, error) {
	r := &Rules{}
	if err := yaml.Unmarshal(yml, r); err != nil {
		return nil, fmt.Errorf("can: %w", err)
	}
	known := func(roles map[string]string, where string, names ...string) error {
		for _, name := range names {
			if _, ok := roles[name]; !ok {
				return fmt.Errorf("can: %s names the role %q, which the file does not have", where, name)
			}
		}
		return nil
	}
	for roles, checks := range map[*map[string]string]map[string]*Check{&r.SiteRoles: r.Site, &r.ControlRoles: r.Control} {
		for name, check := range checks {
			if check == nil || check.Description == "" {
				return nil, fmt.Errorf("can: %s does not say what it is", name)
			} else if err := known(*roles, name, check.Roles...); err != nil {
				return nil, err
			}
		}
	}
	in, rest := map[string]string{}, 0
	for name, group := range r.Stores {
		if group == nil || group.Description == "" {
			return nil, fmt.Errorf("can: the stores %s do not say what they are", name)
		} else if err := known(r.SiteRoles, "the stores "+name, append(slices.Clone(group.Read), group.Change...)...); err != nil {
			return nil, err
		} else if len(group.Stores) == 0 {
			rest++
		}
		for _, store := range group.Stores {
			if other, ok := in[store]; ok {
				return nil, fmt.Errorf("can: the store %s is in %s and in %s", store, other, name)
			}
			in[store] = name
		}
	}
	if rest != 1 {
		return nil, fmt.Errorf("can: the stores need one group with no stores, for each other store, and have %d", rest)
	}
	if err := known(r.SiteRoles, "nightscout", slices.Collect(maps.Keys(r.Nightscout.Roles))...); err != nil {
		return nil, err
	}
	for client, role := range r.ClientRoles {
		if err := known(r.SiteRoles, "the client "+client, string(role)); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// MustLoad is Load of the rules that the binary embeds, which a test loads, so it cannot fail at a start
func MustLoad(yml []byte) *Rules {
	r, err := Load(yml)
	if err != nil {
		panic(err)
	}
	return r
}

// siteCheck is the roles of a check of can.yml that a Go func asks for. A check that the file does not have is a
// mistake in the code, so it panics, at the start.
func siteCheck(name string) []consts.IdentityRole {
	return asked[consts.IdentityRole](TheRules.Site, name)
}

func controlCheck(name string) []consts.ControlRole {
	return asked[consts.ControlRole](TheRules.Control, name)
}

func asked[R ~string](checks map[string]*Check, name string) []R {
	check, ok := checks[name]
	if !ok {
		panic(fmt.Sprintf("can: there is no check %q in can.yml", name))
	}
	check.asked = true
	return rolesOf[R](check.Roles)
}

func rolesOf[R ~string](names []string) []R {
	roles := make([]R, len(names))
	for i, name := range names {
		roles[i] = R(name)
	}
	return roles
}

// group is a group of stores by its name, which panics as siteCheck does
func group(name string) *Group {
	g, ok := TheRules.Stores[name]
	if !ok {
		panic(fmt.Sprintf("can: there are no stores %q in can.yml", name))
	}
	return g
}

// storesOf are the stores of a group
func storesOf(name string) map[string]bool {
	stores := map[string]bool{}
	for _, store := range group(name).Stores {
		stores[store] = true
	}
	return stores
}

// Unasked are the checks of can.yml that no Go func asks for, which a test refuses: a rule that the server does not
// use says nothing true
func Unasked() []string {
	var names []string
	for _, checks := range []map[string]*Check{TheRules.Site, TheRules.Control} {
		for name, check := range checks {
			if !check.asked {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}
