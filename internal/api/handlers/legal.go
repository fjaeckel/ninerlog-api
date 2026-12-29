package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/errcode"
	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/legal"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// SetLegalService attaches the legal documents. Nil publishes none.
func (h *APIHandler) SetLegalService(s *service.LegalService) {
	h.legalService = s
}

func legalRefs(refs *[]generated.LegalDocumentRef) []legal.Ref {
	if refs == nil {
		return nil
	}
	out := make([]legal.Ref, 0, len(*refs))
	for _, ref := range *refs {
		out = append(out, legal.Ref{Type: legal.DocumentType(ref.Type), Version: ref.Version})
	}
	return out
}

func convertLegalRefs(refs []legal.Ref) []generated.LegalDocumentRef {
	out := make([]generated.LegalDocumentRef, 0, len(refs))
	for _, ref := range refs {
		out = append(out, generated.LegalDocumentRef{Type: generated.LegalDocumentType(ref.Type), Version: ref.Version})
	}
	return out
}

// deref returns *p, or the zero value when p is nil.
func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// GetLegalOverview implements GET /legal.
func (h *APIHandler) GetLegalOverview(c *gin.Context) {
	hours := int(service.OperationalRecordRetention / time.Hour)
	resp := generated.LegalOverview{
		Documents: convertLegalRefs(h.legalService.Current()),
		Retention: generated.DataRetention{
			EndedSessionHours:  hours,
			EmailEventHours:    hours,
			DeletionMarkerDays: wholeDays(service.DefaultTombstoneRetention),
		},
	}
	if h.deletionService != nil {
		resp.Retention.DeletionMarkerDays = wholeDays(h.deletionService.Retention())
	}
	if h.unverifiedAccountService != nil {
		cfg := h.unverifiedAccountService.Config()
		days := wholeDays(cfg.ReminderAfter + cfg.Retention)
		resp.Retention.UnverifiedAccountDays = &days
	}
	c.JSON(http.StatusOK, resp)
}

// wholeDays rounds a period up to days.
func wholeDays(d time.Duration) int {
	const day = 24 * time.Hour
	return int((d + day - 1) / day)
}

// GetLegalDocument implements GET /legal/{documentType}.
func (h *APIHandler) GetLegalDocument(c *gin.Context, documentType generated.LegalDocumentTypeParam, params generated.GetLegalDocumentParams) {
	doc, versions, err := h.legalService.Document(
		legal.DocumentType(documentType), deref(params.Version), string(deref(params.Language)))
	if err != nil {
		h.sendNotFoundOr500(c, err, "Document not found", "Failed to load document", service.ErrLegalDocumentNotFound)
		return
	}
	c.JSON(http.StatusOK, generated.LegalDocument{
		Type:     generated.LegalDocumentType(doc.Type),
		Version:  doc.Version,
		Language: doc.Language,
		Title:    doc.Title,
		Markdown: doc.Markdown,
		Versions: versions,
	})
}

// GetLegalDocumentChanges implements GET /legal/{documentType}/changes.
func (h *APIHandler) GetLegalDocumentChanges(c *gin.Context, documentType generated.LegalDocumentTypeParam, params generated.GetLegalDocumentChangesParams) {
	diff, err := h.legalService.Changes(
		legal.DocumentType(documentType), params.From, deref(params.To), string(deref(params.Language)))
	if err != nil {
		h.sendNotFoundOr500(c, err, "Version not found", "Failed to compare versions", service.ErrLegalDocumentNotFound)
		return
	}
	changes := make([]generated.LegalChange, 0, len(diff.Changes))
	for _, change := range diff.Changes {
		segments := make([]generated.LegalChangeSegment, 0, len(change.Segments))
		for _, segment := range change.Segments {
			segments = append(segments, generated.LegalChangeSegment{
				Kind: generated.LegalChangeSegmentKind(segment.Kind),
				Text: segment.Text,
			})
		}
		changes = append(changes, generated.LegalChange{
			Kind:     generated.LegalChangeKind(change.Kind),
			Section:  change.Section,
			Segments: segments,
		})
	}
	c.JSON(http.StatusOK, generated.LegalDocumentChanges{
		Type:     generated.LegalDocumentType(documentType),
		From:     diff.From,
		To:       diff.To,
		Language: diff.Language,
		Changes:  changes,
	})
}

// GetMyLegalStatus implements GET /users/me/legal.
func (h *APIHandler) GetMyLegalStatus(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	h.sendLegalStatus(c, userID)
}

// AcceptLegalDocuments implements POST /users/me/legal.
func (h *APIHandler) AcceptLegalDocuments(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}
	var req generated.AcceptLegalDocumentsJSONRequestBody
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Documents) == 0 {
		h.sendError(c, http.StatusBadRequest, "Invalid request body")
		return
	}
	err := h.legalService.Accept(c.Request.Context(), userID, legalRefs(&req.Documents))
	if errors.Is(err, service.ErrLegalVersionOutdated) {
		h.sendCodedError(c, http.StatusConflict, errcode.LegalVersionOutdated, "A newer version is in effect")
		return
	}
	if err != nil {
		slog.Error("legal acceptance failed", "user_id", userID, "error", err)
		h.sendError(c, http.StatusInternalServerError, "Failed to record acceptance")
		return
	}
	h.sendLegalStatus(c, userID)
}

func (h *APIHandler) sendLegalStatus(c *gin.Context, userID uuid.UUID) {
	statuses, required, err := h.legalService.Status(c.Request.Context(), userID)
	if err != nil {
		slog.Error("legal status lookup failed", "user_id", userID, "error", err)
		h.sendError(c, http.StatusInternalServerError, "Failed to load acceptance status")
		return
	}
	documents := make([]generated.LegalDocumentStatus, 0, len(statuses))
	for _, status := range statuses {
		doc := generated.LegalDocumentStatus{
			Type:       generated.LegalDocumentType(status.Type),
			Version:    status.Version,
			Accepted:   status.AcceptedAt != nil,
			AcceptedAt: status.AcceptedAt,
		}
		if status.PreviousVersion != "" {
			doc.PreviousVersion = &status.PreviousVersion
		}
		documents = append(documents, doc)
	}
	c.JSON(http.StatusOK, generated.LegalStatus{AcceptanceRequired: required, Documents: documents})
}
