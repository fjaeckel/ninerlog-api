package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// HeaderCrewEntriesRenamed reports how many flight crew entries a contact
// rename rewrote. Must stay listed in the CORS ExposeHeaders in
// cmd/api/main.go.
const HeaderCrewEntriesRenamed = "X-Crew-Entries-Renamed"

// ListContacts handles GET /contacts
func (h *APIHandler) ListContacts(c *gin.Context, params generated.ListContactsParams) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	var contacts []*models.Contact
	var err error
	if since := deltaWatermark(params.UpdatedSince); since != nil {
		contacts, err = h.contactService.ListContactsUpdatedSince(c.Request.Context(), userID, *since)
	} else {
		contacts, err = h.contactService.ListContacts(c.Request.Context(), userID)
	}
	if err != nil {
		h.sendError(c, http.StatusInternalServerError, "Failed to retrieve contacts")
		return
	}
	c.JSON(http.StatusOK, nonNil(contacts))
}

// CreateContact handles POST /contacts
func (h *APIHandler) CreateContact(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	var req struct {
		Name  string  `json:"name" binding:"required"`
		Email *string `json:"email"`
		Phone *string `json:"phone"`
		Notes *string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		h.sendError(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	contact := &models.Contact{
		UserID: userID, Name: req.Name, Email: req.Email, Phone: req.Phone, Notes: req.Notes,
	}
	if err := h.contactService.CreateContact(c.Request.Context(), contact); err != nil {
		if errors.Is(err, service.ErrContactNameExists) {
			h.sendError(c, http.StatusConflict, "A contact with this name already exists")
			return
		}
		h.sendError(c, http.StatusBadRequest, "Failed to create contact")
		return
	}
	c.JSON(http.StatusCreated, contact)
}

// GetContact handles GET /contacts/{contactId}
func (h *APIHandler) GetContact(c *gin.Context, contactId openapi_types.UUID) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	contact, err := h.contactService.GetContact(c.Request.Context(), uuid.UUID(contactId), userID)
	if err != nil {
		h.sendContactError(c, err, "Failed to retrieve contact")
		return
	}
	c.JSON(http.StatusOK, contact)
}

// UpdateContact handles PUT /contacts/{contactId}
func (h *APIHandler) UpdateContact(c *gin.Context, contactId openapi_types.UUID) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	var req struct {
		Name  string  `json:"name" binding:"required"`
		Email *string `json:"email"`
		Phone *string `json:"phone"`
		Notes *string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		h.sendError(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	contact := &models.Contact{
		ID: uuid.UUID(contactId), Name: req.Name, Email: req.Email, Phone: req.Phone, Notes: req.Notes,
	}
	renamed, err := h.contactService.UpdateContact(c.Request.Context(), contact, userID)
	if err != nil {
		if errors.Is(err, service.ErrContactNotFound) || errors.Is(err, service.ErrUnauthorizedContact) {
			h.sendError(c, http.StatusNotFound, "Contact not found")
			return
		}
		if errors.Is(err, service.ErrContactNameExists) {
			h.sendError(c, http.StatusConflict, "A contact with this name already exists")
			return
		}
		h.sendError(c, http.StatusBadRequest, "Failed to update contact")
		return
	}
	// A rename rewrites the crew entries of unsigned flights, so a client
	// holding cached flights knows whether it needs to refetch them. The header
	// is listed in the CORS ExposeHeaders in main.go — without that a browser
	// client cannot read it at all.
	c.Header(HeaderCrewEntriesRenamed, strconv.Itoa(renamed))
	c.JSON(http.StatusOK, contact)
}

// ListContactMergeSuggestions handles GET /contacts/merge-suggestions
func (h *APIHandler) ListContactMergeSuggestions(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	suggestions, err := h.contactService.SuggestMerges(c.Request.Context(), userID)
	if err != nil {
		h.sendError(c, http.StatusInternalServerError, "Failed to look for duplicate contacts")
		return
	}
	c.JSON(http.StatusOK, nonNil(suggestions))
}

// MergeContacts handles POST /contacts/{contactId}/merge
func (h *APIHandler) MergeContacts(c *gin.Context, contactId openapi_types.UUID) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	var req generated.ContactMergeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.sendError(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	opts := models.ContactMergeOptions{
		RewriteInstructorNames: req.RewriteInstructorNames != nil && *req.RewriteInstructorNames,
		DryRun:                 req.DryRun != nil && *req.DryRun,
	}
	result, err := h.contactService.MergeContacts(c.Request.Context(), userID, contactId, req.SourceIds, opts)
	switch {
	case errors.Is(err, service.ErrContactMergeSelf):
		h.sendError(c, http.StatusBadRequest, "A contact cannot be merged into itself")
	case errors.Is(err, service.ErrContactMergeSources):
		h.sendError(c, http.StatusBadRequest, fmt.Sprintf("Choose between 1 and %d contacts to merge", service.MaxContactMergeSources))
	case err != nil:
		h.sendContactError(c, err, "Failed to merge contacts")
	default:
		c.JSON(http.StatusOK, result)
	}
}

// DeleteContact handles DELETE /contacts/{contactId}
func (h *APIHandler) DeleteContact(c *gin.Context, contactId openapi_types.UUID) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	if err := h.contactService.DeleteContact(c.Request.Context(), uuid.UUID(contactId), userID); err != nil {
		h.sendContactError(c, err, "Failed to delete contact")
		return
	}
	c.Status(http.StatusNoContent)
}

// SearchContacts handles GET /contacts/search
func (h *APIHandler) SearchContacts(c *gin.Context, params generated.SearchContactsParams) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	if params.Q == "" {
		c.JSON(http.StatusOK, []*models.Contact{})
		return
	}
	contacts, err := h.contactService.SearchContacts(c.Request.Context(), userID, params.Q, 10)
	if err != nil {
		h.sendError(c, http.StatusInternalServerError, "Failed to search contacts")
		return
	}
	c.JSON(http.StatusOK, nonNil(contacts))
}

// sendContactError sends 404 for a missing or foreign contact, else 500 with fallback.
func (h *APIHandler) sendContactError(c *gin.Context, err error, fallback string) {
	h.sendNotFoundOr500(c, err, "Contact not found", fallback, service.ErrContactNotFound, service.ErrUnauthorizedContact)
}
