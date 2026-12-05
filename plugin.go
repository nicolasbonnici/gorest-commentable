package commentable

import (
	"github.com/gofiber/fiber/v3"
	"github.com/nicolasbonnici/gorest-commentable/migrations"
	"github.com/nicolasbonnici/gorest/database"
	"github.com/nicolasbonnici/gorest/plugin"
)

const modulePath = "github.com/nicolasbonnici/gorest-commentable"

var (
	_ plugin.Plugin            = (*CommentablePlugin)(nil)
	_ plugin.EndpointSetup     = (*CommentablePlugin)(nil)
	_ plugin.ManifestProvider  = (*CommentablePlugin)(nil)
	_ plugin.MigrationProvider = (*CommentablePlugin)(nil)
	_ plugin.OpenAPIProvider   = (*CommentablePlugin)(nil)
)

type CommentablePlugin struct {
	config Config
	db     database.Database
}

func NewPlugin() plugin.Plugin {
	return &CommentablePlugin{}
}

func (p *CommentablePlugin) Name() string {
	return "commentable"
}

func (p *CommentablePlugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		Version: plugin.ModuleVersion(modulePath),
		GoREST:  ">=0.8.0 <0.9.0",
		WriteRoutes: []plugin.Route{
			{Method: fiber.MethodPost, Path: "/comments", Public: p.config.AllowAnonymous},
			{Method: fiber.MethodPut, Path: "/comments/:id"},
			{Method: fiber.MethodDelete, Path: "/comments/:id"},
		},
	}
}

func (p *CommentablePlugin) Initialize(raw map[string]any) error {
	cfg, env, err := plugin.DecodeConfig[Config](raw)
	if err != nil {
		return err
	}
	cfg.Database = env.DB
	cfg.AuthMiddleware = env.AuthMiddleware()
	p.config, p.db = *cfg, env.DB
	return nil
}

func (p *CommentablePlugin) SetupEndpoints(router fiber.Router) error {
	if p.db == nil {
		return nil
	}

	RegisterRoutes(router, p.db, &p.config)
	return nil
}

func (p *CommentablePlugin) MigrationSource() any {
	return migrations.GetMigrations()
}

func (p *CommentablePlugin) MigrationDependencies() []string {
	return []string{"gorest-core-auth"}
}

func (p *CommentablePlugin) GetOpenAPIResources() []plugin.OpenAPIResource {
	return []plugin.OpenAPIResource{{
		Name:          "comment",
		PluralName:    "comments",
		BasePath:      "/comments",
		Tags:          []string{"Comments"},
		ResponseModel: CommentResponseDTO{},
		CreateModel:   CommentCreateDTO{},
		UpdateModel:   CommentUpdateDTO{},
		Description:   "Nested comment system",
	}}
}
