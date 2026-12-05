package commentable

import (
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/nicolasbonnici/gorest/databasetest"
	gorestplugin "github.com/nicolasbonnici/gorest/plugin"
	"github.com/nicolasbonnici/gorest/pluginloader"
)

// The loader refuses unguarded write routes from v0.8.0. Anonymous posting is
// allowed only because the manifest declares it public, so turning it off must
// still pass: the create route then carries the guard instead.
func TestWriteRoutesPassTheLoaderCheck(t *testing.T) {
	prev := pluginloader.StrictWriteGuards
	pluginloader.StrictWriteGuards = true
	t.Cleanup(func() { pluginloader.StrictWriteGuards = prev })

	for _, anonymous := range []bool{true, false} {
		p := NewPlugin().(*CommentablePlugin)
		if err := p.Initialize(map[string]any{"database": &databasetest.Fake{}, "allow_anonymous": anonymous}); err != nil {
			t.Fatal(err)
		}
		registry := gorestplugin.NewPluginRegistry()
		registry.Register(p)
		app := fiber.New()

		if err := pluginloader.SetupPluginEndpoints(registry, app, app); err != nil {
			t.Fatalf("allow_anonymous=%v: %v", anonymous, err)
		}
	}
}
