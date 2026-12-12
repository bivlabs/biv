package protocol

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestEveryMethodBelongsToOneOfTheTwelveGroups(t *testing.T) {
	if len(GroupPrefixes) != 12 {
		t.Fatalf("%d groups, the design names 12", len(GroupPrefixes))
	}
	owner := map[string]Group{}
	for g, prefixes := range GroupPrefixes {
		for _, p := range prefixes {
			if other, ok := owner[p]; ok {
				t.Fatalf("prefix %q belongs to both %s and %s", p, other, g)
			}
			owner[p] = g
		}
	}
	seen, used := map[string]bool{}, map[Group]int{}
	for _, s := range Methods {
		if seen[s.Name] {
			t.Fatalf("%s is listed twice", s.Name)
		}
		seen[s.Name] = true
		p, _, ok := strings.Cut(s.Name, "/")
		if !ok || owner[p] != s.Group {
			t.Fatalf("%s: prefix %q is not one of group %s's", s.Name, p, s.Group)
		}
		if got, ok := Lookup(s.Name); !ok || got.Name != s.Name {
			t.Fatalf("Lookup(%q) = %v, %v", s.Name, got.Name, ok)
		}
		used[s.Group]++
	}
	for g := range GroupPrefixes {
		if reserved := g == GroupGoal || g == GroupExtension; (used[g] == 0) != reserved {
			t.Fatalf("group %s has %d methods; only the goal and extension groups are reserved", g, used[g])
		}
	}
	if _, ok := Lookup("thread/unknown"); ok {
		t.Fatal("Lookup found a method that does not exist")
	}
}

func TestEachKindOfMethodCarriesTheTypesItNeeds(t *testing.T) {
	change := reflect.TypeFor[Change]()
	for _, s := range Methods {
		params := reflect.TypeOf(s.Params)
		if params == nil || params.Kind() != reflect.Struct {
			t.Fatalf("%s: params %v is not a struct", s.Name, params)
		}
		embeds := false
		if f, ok := params.FieldByName("Change"); ok && f.Anonymous && f.Type == change {
			embeds = true
		}
		switch s.Kind {
		case Request:
			if r := reflect.TypeOf(s.Result); r == nil || r.Kind() != reflect.Struct {
				t.Fatalf("%s: a request needs a struct result, got %v", s.Name, r)
			}
			if embeds || s.Droppable {
				t.Fatalf("%s: a request carries no seq and is never dropped", s.Name)
			}
		case EngineNotification:
			if s.Result != nil || !embeds {
				t.Fatalf("%s: an engine notification has no result and embeds Change", s.Name)
			}
		case ScreenNotification:
			if s.Result != nil || embeds || s.Droppable {
				t.Fatalf("%s: a screen notification has no result, seq or dropping", s.Name)
			}
		default:
			t.Fatalf("%s: unknown kind %d", s.Name, s.Kind)
		}
	}
	var droppable []string
	for _, s := range Methods {
		if s.Droppable {
			droppable = append(droppable, s.Name)
		}
	}
	if !slices.Equal(droppable, []string{"item/delta"}) {
		t.Fatalf("droppable = %v; only output deltas may be merged or left out", droppable)
	}
}

var snake = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

func TestEveryFieldHasASnakeCaseJSONName(t *testing.T) {
	pkg := reflect.TypeFor[Change]().PkgPath()
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type, string)
	walk = func(typ reflect.Type, at string) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || typ.PkgPath() != pkg || seen[typ] {
			return
		}
		seen[typ] = true
		for f := range typ.Fields() {
			if f.Anonymous {
				walk(f.Type, at)
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !snake.MatchString(name) {
				t.Errorf("%s.%s (in %s): json name %q is not snake_case", typ.Name(), f.Name, at, name)
			}
			walk(f.Type, at)
		}
	}
	for _, s := range Methods {
		walk(reflect.TypeOf(s.Params), s.Name)
		if s.Result != nil {
			walk(reflect.TypeOf(s.Result), s.Name)
		}
	}
	if len(seen) < 60 {
		t.Fatalf("walked only %d types; the walk is broken", len(seen))
	}
}

func TestAnEngineNotificationPutsSeqBesideItsFields(t *testing.T) {
	data, err := json.Marshal(TurnChanged{Change: Change{Seq: 42}, Turn: Turn{ID: "t1", State: TurnRunning}})
	if err != nil {
		t.Fatal(err)
	}
	var flat map[string]json.RawMessage
	if err := json.Unmarshal(data, &flat); err != nil {
		t.Fatal(err)
	}
	if string(flat["seq"]) != "42" || flat["turn"] == nil || flat["Change"] != nil {
		t.Fatalf("notification = %s", data)
	}
}
