package handlers

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/importtemplate"
	"github.com/fjaeckel/ninerlog-api/pkg/registration"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// detectImportFormat matches a file's header row against the template
// catalogue in internal/service/importtemplate and returns the format to
// record plus the suggested column mappings.
//
// Detection is best-effort by design: an unrecognised file falls back to the
// generic CSV format and the cross-vendor alias table, so it still reaches the
// mapping screen rather than being rejected.
func detectImportFormat(headers []string) (*importtemplate.Template, generated.ImportFormat, []generated.ImportColumnMapping) {
	tpl, format, mappings := importtemplate.DetectAndSuggest(headers)
	return tpl, generated.ImportFormat(format), toGeneratedMappings(mappings)
}

func toGeneratedMappings(mappings []importtemplate.Mapping) []generated.ImportColumnMapping {
	out := make([]generated.ImportColumnMapping, 0, len(mappings))
	for _, m := range mappings {
		gm := generated.ImportColumnMapping{
			SourceColumn: m.SourceColumn,
			TargetField:  generated.ImportField(m.TargetField),
		}
		if m.DateFormat != "" {
			df := m.DateFormat
			gm.DateFormat = &df
		}
		out = append(out, gm)
	}
	return out
}

// toGeneratedTemplate converts a catalogue entry into its API representation.
func toGeneratedTemplate(t *importtemplate.Template) generated.ImportTemplate {
	out := generated.ImportTemplate{
		Id:           generated.ImportFormat(t.ID),
		Name:         t.Name,
		Description:  t.Description,
		Confidence:   generated.ImportTemplateConfidence(t.Confidence),
		ExportSteps:  append([]string(nil), t.ExportSteps...),
		AutoDetected: len(t.Signature) > 0 && t.MinSignatureHits > 0,
		Regions:      make([]generated.ImportTemplateRegions, 0, len(t.Regions)),
	}
	for _, r := range t.Regions {
		out.Regions = append(out.Regions, generated.ImportTemplateRegions(r))
	}
	if t.Vendor != "" {
		v := t.Vendor
		out.Vendor = &v
	}
	if t.Website != "" {
		w := t.Website
		out.Website = &w
	}
	return out
}

// ListImportTemplates implements GET /imports/templates
func (h *APIHandler) ListImportTemplates(c *gin.Context) {
	if _, err := h.getUserIDFromContext(c); err != nil {
		h.sendError(c, http.StatusUnauthorized, "Unauthorized")
		return
	}

	templates := importtemplate.All()
	out := make([]generated.ImportTemplate, 0, len(templates))
	for _, t := range templates {
		out = append(out, toGeneratedTemplate(t))
	}
	c.JSON(http.StatusOK, generated.ImportTemplateList{Templates: out})
}

// UploadImportFile implements POST /imports/upload
func (h *APIHandler) UploadImportFile(c *gin.Context) {
	userID, err := h.getUserIDFromContext(c)
	if err != nil {
		h.sendError(c, http.StatusUnauthorized, "Unauthorized")
		return
	}

	cleanupOldSessions()

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		h.sendError(c, http.StatusBadRequest, "No file uploaded")
		return
	}
	defer func() { _ = file.Close() }()

	if header.Size > 10*1024*1024 {
		h.sendError(c, http.StatusBadRequest, "File too large (max 10 MB)")
		return
	}

	data, err := io.ReadAll(file)
	if err != nil {
		h.sendError(c, http.StatusBadRequest, "Failed to read file")
		return
	}

	fileName := header.Filename
	var columns []string
	var rows []map[string]string
	var aircraftData []map[string]string
	var format generated.ImportFormat
	var detected *importtemplate.Template
	var suggested []generated.ImportColumnMapping

	lower := strings.ToLower(fileName)
	if strings.HasSuffix(lower, ".csv") || strings.HasSuffix(lower, ".txt") {
		columns, rows, aircraftData, err = parseCSV(data)
		if err != nil {
			// The specific reason matters: "no flights in this file" and
			// "this is not a CSV" send the pilot to two different places.
			h.sendError(c, http.StatusBadRequest, "Failed to parse CSV file: "+err.Error())
			return
		}
		detected, format, suggested = detectImportFormat(columns)
		suggestDurationFormats(suggested, rows)
	} else {
		h.sendError(c, http.StatusBadRequest, "Unsupported file format. Please upload a CSV file.")
		return
	}

	token := newUploadToken()
	if err := storeSession(token, &uploadSession{
		userID:    userID,
		fileName:  fileName,
		format:    format,
		columns:   columns,
		rows:      rows,
		aircraft:  aircraftData,
		createdAt: time.Now(),
	}); err != nil {
		h.sendError(c, http.StatusTooManyRequests,
			"Too many pending imports. Complete or discard an existing upload before starting another.")
		return
	}

	// Build preview rows (first 5)
	previewRows := rows
	if len(previewRows) > 5 {
		previewRows = previewRows[:5]
	}

	resp := generated.ImportUploadResponse{
		UploadToken:       token,
		Format:            format,
		Columns:           columns,
		PreviewRows:       previewRows,
		TotalRows:         len(rows),
		SuggestedMappings: suggested,
	}
	if detected != nil {
		tpl := toGeneratedTemplate(detected)
		resp.DetectedTemplate = &tpl
	}
	c.JSON(http.StatusOK, resp)
}

// PreviewImport implements POST /imports/preview
func (h *APIHandler) PreviewImport(c *gin.Context) {
	userID, authed := h.requireUserID(c)
	if !authed {
		return
	}

	var req generated.ImportPreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.sendError(c, http.StatusBadRequest, "Invalid request body")
		return
	}

	sessionMu.Lock()
	session, ok := uploadSessions[req.UploadToken]
	sessionMu.Unlock()
	if !ok || session.userID != userID {
		h.sendError(c, http.StatusNotFound, "Upload session not found or expired")
		return
	}

	// Build mapping lookup: sourceColumn → targetField
	mappingLookup := make(map[string]generated.ImportColumnMapping)
	for _, m := range req.Mappings {
		mappingLookup[m.SourceColumn] = m
	}

	// Persist user-confirmed mappings on the session; the confirm endpoint
	// does not re-send mappings.
	sessionMu.Lock()
	session.mappings = append(session.mappings[:0], req.Mappings...)
	sessionMu.Unlock()

	// Get existing flights for duplicate detection
	existingFlights, _ := h.flightService.ListFlights(c.Request.Context(), userID, nil)

	// Build a registration → type lookup from the user's fleet.
	aircraftTypes := h.newImportTypeLookup(c, userID)
	// Also seed from the ForeFlight Aircraft Table in this upload session.
	for _, acRow := range session.aircraft {
		reg := registration.Canonical(acRow["AircraftID"])
		typeCode := strings.ToUpper(strings.TrimSpace(acRow["TypeCode"]))
		if reg != "" && typeCode != "" {
			if !aircraftTypes.has(reg) {
				aircraftTypes.extra[reg] = typeCode
			}
		}
	}

	var flights []generated.ImportPreviewFlight
	validCount, dupCount, errCount := 0, 0, 0
	auxColumns := sessionAuxColumns(session)
	resolveDurationFormats(mappingLookup, auxColumns, session.rows)

	for i, row := range session.rows {
		flight, _, errs := mapImportRow(row, mappingLookup, auxColumns, aircraftTypes)
		rowIdx := i + 1

		if len(errs) > 0 {
			errDetails := make([]struct {
				Field   *string `json:"field,omitempty"`
				Message *string `json:"message,omitempty"`
			}, len(errs))
			for j, e := range errs {
				errDetails[j] = struct {
					Field   *string `json:"field,omitempty"`
					Message *string `json:"message,omitempty"`
				}{Field: &e.field, Message: &e.message}
			}
			flights = append(flights, generated.ImportPreviewFlight{
				RowIndex: rowIdx,
				Status:   "error",
				Flight:   flight,
				Errors:   &errDetails,
			})
			errCount++
			continue
		}

		// Duplicate detection
		skipDups := req.SkipDuplicates == nil || *req.SkipDuplicates
		if skipDups {
			if dupID := findDuplicate(flight, existingFlights); dupID != nil {
				flights = append(flights, generated.ImportPreviewFlight{
					RowIndex:         rowIdx,
					Status:           "duplicate",
					Flight:           flight,
					ExistingFlightId: dupID,
				})
				dupCount++
				continue
			}
		}

		flights = append(flights, generated.ImportPreviewFlight{
			RowIndex: rowIdx,
			Status:   "valid",
			Flight:   flight,
		})
		validCount++
	}

	c.JSON(http.StatusOK, generated.ImportPreviewResponse{
		UploadToken:    req.UploadToken,
		TotalRows:      len(session.rows),
		ValidCount:     validCount,
		DuplicateCount: dupCount,
		ErrorCount:     errCount,
		Flights:        flights,
	})
}

// ListImports implements GET /imports
func (h *APIHandler) ListImports(c *gin.Context, params generated.ListImportsParams) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	page := 1
	pageSize := 20
	if params.Page != nil && *params.Page > 0 {
		page = *params.Page
	}
	if params.PageSize != nil && *params.PageSize > 0 {
		pageSize = *params.PageSize
	}

	total, err := h.flightImportRepo.CountByUserID(c.Request.Context(), userID)
	if err != nil {
		slog.Error("imports: count failed", "error", err)
		total = 0
	}

	records, err := h.flightImportRepo.ListByUserID(c.Request.Context(), userID, pageSize, (page-1)*pageSize)
	if err != nil {
		h.sendError(c, http.StatusInternalServerError, "Failed to list imports")
		return
	}

	var results []generated.ImportResult
	for _, rec := range records {
		results = append(results, importResultFromModel(rec))
	}
	if results == nil {
		results = []generated.ImportResult{}
	}

	totalPages := (total + pageSize - 1) / pageSize
	c.JSON(http.StatusOK, generated.PaginatedImports{
		Data: results,
		Pagination: struct {
			Page       int `json:"page"`
			PageSize   int `json:"pageSize"`
			Total      int `json:"total"`
			TotalPages int `json:"totalPages"`
		}{Page: page, PageSize: pageSize, Total: total, TotalPages: totalPages},
	})
}

// GetImport implements GET /imports/{importId}
func (h *APIHandler) GetImport(c *gin.Context, importId generated.ImportId) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	rec, err := h.flightImportRepo.GetByIDForUser(c.Request.Context(), uuid.UUID(importId), userID)
	if err != nil {
		h.sendError(c, http.StatusNotFound, "Import not found")
		return
	}

	c.JSON(http.StatusOK, importResultFromModel(rec))
}

// importResultFromModel maps a stored import record onto the API shape. The
// stored flight-id array and error JSON are deliberately not expanded — list
// and detail views have never returned them, only the counts.
func importResultFromModel(rec *models.FlightImport) generated.ImportResult {
	return generated.ImportResult{
		Id:             openapi_types.UUID(rec.ID),
		UserId:         openapi_types.UUID(rec.UserID),
		FileName:       rec.FileName,
		Format:         generated.ImportFormat(rec.Format),
		Status:         generated.ImportStatus(rec.Status),
		TotalRows:      rec.TotalRows,
		ImportedCount:  rec.ImportedCount,
		SkippedCount:   rec.SkippedCount,
		ErrorCount:     rec.ErrorCount,
		DuplicateCount: rec.DuplicateCount,
		CreatedAt:      rec.CreatedAt,
	}
}
