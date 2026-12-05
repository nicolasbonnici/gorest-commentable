package commentable

import (
	gorestrouter "github.com/nicolasbonnici/gorest/router"
	"time"

	"github.com/gofiber/fiber/v3"
	auth "github.com/nicolasbonnici/gorest/auth"
	"github.com/nicolasbonnici/gorest/crud"
	"github.com/nicolasbonnici/gorest/database"
	"github.com/nicolasbonnici/gorest/processor"
	rbac "github.com/nicolasbonnici/gorest/rbac"
)

const MaxFilterValuesPerField = 50

type CommentResource struct {
	processor processor.Processor[Comment, CommentCreateDTO, CommentUpdateDTO, CommentResponseDTO]
	crud      *crud.CRUD[Comment]
	hooks     *CommentHooks
	config    *Config
}

func RegisterCommentRoutes(r fiber.Router, db database.Database, config *Config) {
	rbacConfig := rbac.Config{
		DefaultPolicy: rbac.DenyAll,
		SuperuserRole: "admin",
		RoleHierarchy: map[string][]string{
			"writer":    {"moderator"},
			"moderator": {"reader"},
		},
		CacheEnabled:       true,
		CacheTTL:           300,
		StrictMode:         false,
		DefaultFieldPolicy: "deny",
	}

	voter, err := rbac.NewVoter(rbacConfig)
	if err != nil {
		panic("failed to create RBAC voter: " + err.Error())
	}

	commentCRUD := crud.New[Comment](db)
	hooks := NewCommentHooks(db, config, voter)
	converter := &CommentConverter{}

	fieldMapping := map[string]string{
		"id":            "id",
		"userId":        "user_id",
		"commentableId": "commentable_id",
		"commentable":   "commentable",
		"parentId":      "parent_id",
		"content":       "content",
		"status":        "status",
		"ipAddress":     "ip_address",
		"userAgent":     "user_agent",
		"updatedAt":     "updated_at",
		"createdAt":     "created_at",
	}

	proc := processor.New(processor.ProcessorConfig[Comment, CommentCreateDTO, CommentUpdateDTO, CommentResponseDTO]{
		DB:                 db,
		CRUD:               commentCRUD,
		Converter:          converter,
		PaginationLimit:    config.PaginationLimit,
		PaginationMaxLimit: config.MaxPaginationLimit,
		FieldMap:           fieldMapping,
		AllowedFields:      []string{"id", "userId", "commentableId", "commentable", "parentId", "content", "status", "ipAddress", "userAgent", "updatedAt", "createdAt"},
	}).
		WithCreateHook(hooks.Create).
		WithUpdateHook(hooks.Update).
		WithDeleteHook(hooks.Delete).
		WithGetByIDHook(hooks.GetByID).
		WithGetAllHook(hooks.GetAll)

	res := &CommentResource{
		processor: proc,
		crud:      commentCRUD,
		hooks:     hooks,
		config:    config,
	}

	read := rbac.ReadChain(config.chains())
	write := rbac.WriteChain(db, config.chains())

	// Posting is public when anonymous comments are allowed (the manifest
	// declares it so, and the create hook applies anti-spam); otherwise it
	// needs an authenticated caller like any other write.
	create := write
	if config.AllowAnonymous {
		create = read
	}

	gorestrouter.Mount(r.Get, "/comments", read, res.GetAll)
	gorestrouter.Mount(r.Get, "/comments/thread", read, res.GetThread)
	gorestrouter.Mount(r.Get, "/comments/challenge", read, res.Challenge)
	gorestrouter.Mount(r.Get, "/comments/:id", read, res.GetByID)
	gorestrouter.Mount(r.Post, "/comments", create, res.Create)
	gorestrouter.Mount(r.Put, "/comments/:id", write, res.Update)
	gorestrouter.Mount(r.Delete, "/comments/:id", write, res.Delete)
}

func (r *CommentResource) Create(c fiber.Ctx) error {
	return r.processor.Create(c)
}

// Challenge issues a proof-of-work challenge for anonymous commenters to solve
// before posting. It is only available when anti-spam is enabled.
func (r *CommentResource) Challenge(c fiber.Ctx) error {
	svc := r.hooks.antispam
	if svc == nil || !svc.Enabled() {
		return fiber.NewError(fiber.StatusNotFound, "anti-spam is not enabled")
	}
	return c.JSON(fiber.Map{
		"challenge":  svc.IssueChallenge(time.Now()),
		"bits":       svc.PoWBits(),
		"expires_in": int(svc.ChallengeTTL().Seconds()),
	})
}

func (r *CommentResource) GetByID(c fiber.Ctx) error {
	return r.processor.GetByID(c)
}

func (r *CommentResource) GetAll(c fiber.Ctx) error {
	return r.processor.GetAll(c)
}

func (r *CommentResource) GetThread(c fiber.Ctx) error {
	commentableType := c.Query("commentable")
	commentableID := c.Query("commentableId")
	if commentableType == "" || commentableID == "" {
		return fiber.NewError(fiber.StatusBadRequest, "commentable and commentableId are required")
	}
	if !r.config.IsAllowedType(commentableType) {
		return fiber.NewError(fiber.StatusBadRequest, "commentable type is not allowed")
	}

	roots, err := fetchThread(
		auth.Context(c),
		r.crud,
		r.config,
		commentableType,
		commentableID,
		r.hooks.statusConditions(c),
	)
	if err != nil {
		return fiber.NewError(fiber.StatusInternalServerError, "failed to fetch comment thread")
	}

	return c.JSON(fiber.Map{"data": roots})
}

func (r *CommentResource) Update(c fiber.Ctx) error {
	return r.processor.Update(c)
}

func (r *CommentResource) Delete(c fiber.Ctx) error {
	return r.processor.Delete(c)
}
