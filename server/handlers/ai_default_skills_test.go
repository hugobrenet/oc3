package serverhandlers

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/opensvc/oc3/migrate"
	"github.com/opensvc/oc3/server"
)

// aiDefaultSkills are the skills the migration ai_default_skills ships.
var aiDefaultSkills = []string{"investigate-alert", "check-thresholds", "node-changes", "service-availability", "diagnose-object", "node-maintenance"}

// aiDefaultSkillInsert is a statement of the migration ai_default_skills, as
// migrate.Split gives it: its SQL strings, quotes doubled, are the name, the
// backend, the frontmatter, the body and the name again.
var aiDefaultSkillInsert = regexp.MustCompile(`^INSERT INTO ai_skills \(name, backends, frontmatter, body, size, digest, updated, updated_by\)` +
	` SELECT '((?:[^']|'')*)', '((?:[^']|'')*)', '((?:[^']|'')*)', s\.body, LENGTH\(s\.body\), CONCAT\('sha256:', SHA2\(s\.body, 256\)\), NOW\(\), 'migration'` +
	` FROM \(SELECT '((?:[^']|'')*)' AS body\) AS s WHERE NOT EXISTS \(SELECT 1 FROM ai_skills WHERE name = '((?:[^']|'')*)'\)$`)

// aiDefaultSkill is a skill of the migration, its strings unquoted.
type aiDefaultSkill struct {
	name, backend, frontmatter, body string
}

// aiDefaultSkillsOf reads the skills of the migration ai_default_skills,
// failing on a statement of another form.
func aiDefaultSkillsOf(t *testing.T) ([]aiDefaultSkill, []string) {
	t.Helper()
	all, err := migrate.All()
	if err != nil {
		t.Fatal(err)
	}
	unquote := func(s string) string { return strings.ReplaceAll(s, "''", "'") }
	for _, m := range all {
		if m.Name != "ai_default_skills" {
			continue
		}
		var skills []aiDefaultSkill
		for _, s := range m.Statements {
			match := aiDefaultSkillInsert.FindStringSubmatch(s)
			if match == nil {
				t.Fatalf("%s: a statement of another form: %.200s", m, s)
			}
			if match[1] != match[5] {
				t.Fatalf("%s: inserts %q when %q is absent", m, match[1], match[5])
			}
			skills = append(skills, aiDefaultSkill{name: unquote(match[1]), backend: unquote(match[2]), frontmatter: unquote(match[3]), body: unquote(match[4])})
		}
		return skills, m.Statements
	}
	t.Fatal("no migration ai_default_skills")
	return nil, nil
}

// TestAIDefaultSkillsMigration checks that the skills the migration inserts
// are those the API would store: the same checks, the same frontmatter, the
// SQL computing the size and the digest from the body, with no backslash
// whose meaning would depend on the sql_mode.
func TestAIDefaultSkillsMigration(t *testing.T) {
	skills, _ := aiDefaultSkillsOf(t)
	var names []string
	for _, skill := range skills {
		names = append(names, skill.name)
		if strings.Contains(skill.body, `\`) || strings.Contains(skill.frontmatter, `\`) {
			t.Errorf("%s: a backslash", skill.name)
		}
		c, err := checkAISkill(server.AISkillInput{Backends: []server.AIBackend{server.AIBackend(skill.backend)}, Body: skill.body}, skill.name)
		if err != nil {
			t.Errorf("%s: refused by the API: %v", skill.name, err)
			continue
		}
		if c.Frontmatter != skill.frontmatter {
			t.Errorf("%s: frontmatter\n%s\nthe API gives\n%s", skill.name, skill.frontmatter, c.Frontmatter)
		}
		if !reflect.DeepEqual(c.Backends, []string{skill.backend}) || len(c.Publications) != 0 {
			t.Errorf("%s: backends %q, publications %v", skill.name, c.Backends, c.Publications)
		}
	}
	if !reflect.DeepEqual(names, aiDefaultSkills) {
		t.Errorf("skills %q, want %q", names, aiDefaultSkills)
	}
}

// TestAIDefaultSkillsMigrationOnMariaDB runs the migration on MariaDB: the
// size and the digest the SQL computes are those of the API, a non ASCII
// character included, and the statements run again keep a skill an
// administrator changed.
func TestAIDefaultSkillsMigrationOnMariaDB(t *testing.T) {
	_, pool := aiTestAPI(t)
	skills, statements := aiDefaultSkillsOf(t)
	for _, s := range statements {
		if _, err := pool.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, skill := range skills {
		want, err := checkAISkill(server.AISkillInput{Backends: []server.AIBackend{server.AIBackend(skill.backend)}, Body: skill.body}, skill.name)
		if err != nil {
			t.Fatal(err)
		}
		var backends, frontmatter, body, digest, by string
		var size int
		if err := pool.QueryRow("SELECT backends, frontmatter, body, size, digest, updated_by FROM ai_skills WHERE name = ?", skill.name).
			Scan(&backends, &frontmatter, &body, &size, &digest, &by); err != nil {
			t.Fatalf("%s: %v", skill.name, err)
		}
		if backends != skill.backend || frontmatter != want.Frontmatter || body != want.Body || size != want.Size || digest != want.Digest || by != "migration" {
			t.Errorf("%s: backends %q, size %d (%d), digest %s (%s), by %q, body equal %v", skill.name, backends, size, want.Size, digest, want.Digest, by, body == want.Body)
		}
	}
	// An administrator's change is kept, and no skill is inserted twice.
	if _, err := pool.Exec("UPDATE ai_skills SET body = 'changed', digest = 'sha256:changed' WHERE name = 'node-changes'"); err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		if _, err := pool.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var body string
	if err := pool.QueryRow("SELECT COUNT(*), MAX(CASE WHEN name = 'node-changes' THEN body END) FROM ai_skills").Scan(&n, &body); err != nil {
		t.Fatal(err)
	}
	if n != len(aiDefaultSkills) || body != "changed" {
		t.Errorf("%d skills, node-changes %q", n, body)
	}
}
