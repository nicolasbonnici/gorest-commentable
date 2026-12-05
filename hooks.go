package commentable

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"

	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	auth "github.com/nicolasbonnici/gorest/auth"
	"github.com/nicolasbonnici/gorest/crud"
	"github.com/nicolasbonnici/gorest/database"
	"github.com/nicolasbonnici/gorest/query"
	rbac "github.com/nicolasbonnici/gorest/rbac"

	"github.com/nicolasbonnici/gorest-commentable/antispam"
)

type CommentHooks struct {
	db         database.Database
	config     *Config
	voter      rbac.Voter
	antispam   *antispam.Service
	getComment func(ctx context.Context, id any) (*Comment, error)
}

func NewCommentHooks(db database.Database, config *Config, voter rbac.Voter) *CommentHooks {
	h := &CommentHooks{
		db:       db,
		config:   config,
		voter:    voter,
		antispam: antispam.New(config.AntiSpam),
	}
	h.getComment = h.defaultGetComment
	return h
}

func (h *CommentHooks) Create(c fiber.Ctx, dto CommentCreateDTO, model *Comment) error {
	if !h.config.IsAllowedType(dto.Commentable) {
		return fiber.NewError(fiber.StatusBadRequest, "commentable type is not allowed")
	}

	user := auth.GetAuthenticatedUser(c)
	if !h.config.AllowAnonymous && user == nil {
		return fiber.NewError(fiber.StatusUnauthorized, "authentication required to comment")
	}

	// Anti-spam enforcement applies only to anonymous submissions; authenticated
	// users already carry accountability through their account. Every layer is a
	// no-op unless explicitly enabled in config.
	if user == nil && h.antispam.Enabled() {
		sub := antispam.Submission{
			IP:        c.IP(),
			Target:    dto.Commentable + ":" + dto.CommentableId,
			Challenge: dto.Challenge,
			Solution:  dto.Solution,
			Honeypot:  dto.Website,
		}
		if err := h.antispam.CheckSubmission(sub, time.Now()); err != nil {
			if errors.Is(err, antispam.ErrRateLimited) {
				return fiber.NewError(fiber.StatusTooManyRequests, "too many comments, please try again later")
			}
			// All other anti-spam failures collapse to one generic message so the
			// specific layer that rejected the request is not disclosed.
			return fiber.NewError(fiber.StatusBadRequest, "anti-spam verification failed")
		}
	}

	// The target is a required UUID column. Left unset, or set to anything the
	// column cannot hold, it used to travel all the way to the driver, which
	// answered with `invalid input syntax for type uuid: ""` and had that text
	// repeated to the caller. A missing field is a request problem and is
	// answered here, in the caller's vocabulary.
	// Read from the DTO, like the checks above and below it: the converter has
	// normally already copied it onto the model, but the hook's inputs are the
	// caller's, and validating the copy would miss a caller that supplied one
	// and not the other.
	if strings.TrimSpace(dto.CommentableId) == "" {
		return fiber.NewError(fiber.StatusBadRequest, "commentableId is required")
	}
	if _, err := uuid.Parse(dto.CommentableId); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "commentableId must be a valid identifier")
	}

	// parent_id is nullable, so an empty string is not the same as absent: it
	// is a value the column cannot hold. Treat it as absent rather than pass
	// it down.
	if model.ParentId != nil {
		parent := strings.TrimSpace(*model.ParentId)
		if parent == "" {
			model.ParentId = nil
		} else if _, err := uuid.Parse(parent); err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "parentId must be a valid identifier")
		}
	}

	content := strings.TrimSpace(dto.Content)
	if content == "" {
		return fiber.NewError(fiber.StatusBadRequest, "content cannot be empty")
	}

	if len(content) > h.config.MaxContentLength {
		return fiber.NewError(fiber.StatusBadRequest, "content exceeds maximum length")
	}

	model.Content = html.EscapeString(content)

	// Set system fields
	if model.Id == "" {
		model.Id = uuid.New().String()
	}
	if model.Status == "" {
		model.Status = h.config.DefaultStatus
	}

	if user != nil {
		model.UserId = &user.UserID
	}

	ipAddress := c.IP()
	if ipAddress != "" {
		model.IpAddress = &ipAddress
	}

	userAgent := c.Get("User-Agent")
	if userAgent != "" {
		model.UserAgent = &userAgent
	}

	// Validate RBAC for authenticated users
	// For anonymous users, the CRUD layer's NoOpHooks will allow all fields
	if user != nil {
		// Temporarily clear system fields before custom RBAC validation
		tempId := model.Id
		tempUserId := model.UserId
		tempIpAddress := model.IpAddress
		tempUserAgent := model.UserAgent
		tempStatus := model.Status

		model.Id = ""
		model.UserId = nil
		model.IpAddress = nil
		model.UserAgent = nil
		model.Status = ""

		ctx := auth.Context(c)
		if err := h.voter.ValidateWrite(ctx, model); err != nil {
			return fiber.NewError(fiber.StatusForbidden, fmt.Sprintf("insufficient permissions: %v", err))
		}

		// Restore system fields
		model.Id = tempId
		model.UserId = tempUserId
		model.IpAddress = tempIpAddress
		model.UserAgent = tempUserAgent
		model.Status = tempStatus
	}

	return nil
}

func (h *CommentHooks) Update(c fiber.Ctx, dto CommentUpdateDTO, model *Comment) error {
	if dto.Content == nil && dto.Status == nil {
		return fiber.NewError(fiber.StatusBadRequest, "at least one field must be provided")
	}

	id := c.Params("id")
	ctx := auth.Context(c)

	existing, err := h.getComment(ctx, id)
	if err != nil {
		return fiber.NewError(fiber.StatusNotFound, "Comment not found")
	}

	if err := h.checkOwnership(c, existing); err != nil {
		return err
	}

	// Populate model from existing
	*model = *existing

	if dto.Content != nil {
		sanitized, err := h.validateAndSanitizeContent(*dto.Content)
		if err != nil {
			return err
		}
		model.Content = sanitized
		existing.Content = sanitized
	}

	if dto.Status != nil {
		if err := h.validateStatus(*dto.Status); err != nil {
			return err
		}
		model.Status = *dto.Status
		existing.Status = *dto.Status
	}

	updateItem := *existing
	updateItem.Id = ""
	updateItem.UserId = nil
	updateItem.CreatedAt = nil
	updateItem.UpdatedAt = nil
	updateItem.IpAddress = nil
	updateItem.UserAgent = nil

	if err := h.voter.ValidateWrite(ctx, &updateItem); err != nil {
		return fiber.NewError(fiber.StatusForbidden, fmt.Sprintf("insufficient permissions: %v", err))
	}

	return nil
}

func (h *CommentHooks) checkOwnership(c fiber.Ctx, existing *Comment) error {
	// Anonymous comment - only moderators can edit
	if existing.UserId == nil {
		if h.isModerator(c) {
			return nil
		}
		return fiber.NewError(fiber.StatusForbidden, "Only moderators can edit anonymous comments")
	}

	// Authenticated comment - must be owner or moderator
	user := auth.GetAuthenticatedUser(c)
	if user == nil {
		return fiber.NewError(fiber.StatusForbidden, "You must be authenticated to edit this comment")
	}

	if *existing.UserId == user.UserID || h.isModerator(c) {
		return nil
	}

	return fiber.NewError(fiber.StatusForbidden, "You can only edit your own comments")
}

func (h *CommentHooks) validateAndSanitizeContent(content string) (string, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return "", fiber.NewError(fiber.StatusBadRequest, "content cannot be empty")
	}

	if len(trimmed) > h.config.MaxContentLength {
		return "", fiber.NewError(fiber.StatusBadRequest, "content exceeds maximum length")
	}

	return html.EscapeString(trimmed), nil
}

func (h *CommentHooks) validateStatus(status string) error {
	for _, s := range ValidStatuses {
		if status == s {
			return nil
		}
	}
	return fiber.NewError(fiber.StatusBadRequest, fmt.Sprintf("invalid status value (allowed: %v)", ValidStatuses))
}

func (h *CommentHooks) Delete(c fiber.Ctx, id any) error {
	ctx := auth.Context(c)

	existing, err := h.getComment(ctx, id)
	if err != nil {
		return fiber.NewError(fiber.StatusNotFound, "Comment not found")
	}

	// Anonymous comment - only moderators can delete
	if existing.UserId == nil {
		if h.isModerator(c) {
			return nil
		}
		return fiber.NewError(fiber.StatusForbidden, "Only moderators can delete anonymous comments")
	}

	// Authenticated comment - must be owner or moderator
	user := auth.GetAuthenticatedUser(c)
	if user == nil {
		return fiber.NewError(fiber.StatusForbidden, "You must be authenticated to delete this comment")
	}

	if *existing.UserId == user.UserID || h.isModerator(c) {
		return nil
	}

	return fiber.NewError(fiber.StatusForbidden, "You can only delete your own comments")
}

func (h *CommentHooks) GetByID(c fiber.Ctx, id any) error {
	ctx := auth.Context(c)

	comment, err := h.getComment(ctx, id)
	if err != nil {
		return fiber.NewError(fiber.StatusNotFound, "Comment not found")
	}

	if comment.Status == StatusAwaiting && !h.isModerator(c) {
		return fiber.NewError(fiber.StatusNotFound, "Comment not found")
	}

	return nil
}

func (h *CommentHooks) GetAll(c fiber.Ctx, conditions *[]query.Condition, orderBy *[]crud.OrderByClause) error {
	*conditions = append(*conditions, h.statusConditions(c)...)
	return nil
}

// statusConditions returns the status visibility filter for the caller: admins
// see everything (no filter), moderators additionally see awaiting/moderated
// comments, everyone else only published ones.
func (h *CommentHooks) statusConditions(c fiber.Ctx) []query.Condition {
	if h.isAdmin(c) {
		return nil
	}
	if h.isModerator(c) {
		return []query.Condition{query.In("status", StatusPublished, StatusAwaiting, StatusModerated)}
	}
	return []query.Condition{query.Eq("status", StatusPublished)}
}

func (h *CommentHooks) isAdmin(c fiber.Ctx) bool {
	roles, ok := rbac.GetRoles(auth.Context(c))
	if !ok || len(roles) == 0 {
		return false
	}
	return h.voter.IsSuperuser(roles)
}

func (h *CommentHooks) isModerator(c fiber.Ctx) bool {
	roles, ok := rbac.GetRoles(auth.Context(c))
	if !ok || len(roles) == 0 {
		return false
	}
	// Superusers (admin) have all privileges including moderator
	if h.voter.IsSuperuser(roles) {
		return true
	}
	return rbac.HasRole(roles, "moderator", h.voter.GetConfig().RoleHierarchy)
}

func (h *CommentHooks) defaultGetComment(ctx context.Context, id any) (*Comment, error) {
	idStr, ok := id.(string)
	if !ok {
		return nil, errors.New("invalid ID type")
	}
	return crud.New[Comment](h.db).GetByID(ctx, idStr)
}
