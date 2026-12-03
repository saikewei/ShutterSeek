package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"gorm.io/gorm"

	"shutterseek/internal/model"
)

var (
	ErrBotForbidden   = errors.New("bot access forbidden")
	ErrBotNotFound    = errors.New("bot resource not found")
	ErrBotBadRequest  = errors.New("bot invalid request")
	ErrBotUnavailable = errors.New("bot service unavailable")
)

const (
	defaultBotQueryLimit = 20
	maxBotQueryLimit     = 60
	maxBotExcludeIDs     = 500

	botOrigConcurrency  = 2
	botThumbConcurrency = 4
	maxBotThumbEdge     = 1080
	minBotThumbEdge     = 64
	defaultBotQuality   = 85
	minBotQuality       = 50
	maxBotQuality       = 95
	maxBotDecodeDim     = 4096
)

// BotOriginalURL returns the authenticated bot original image URL for photo id.
func BotOriginalURL(id int64) string {
	return fmt.Sprintf("/api/v1/bot/photos/%d/original", id)
}

// BotThumbnailURL returns the authenticated bot thumbnail URL for photo id.
func BotThumbnailURL(id int64) string {
	return fmt.Sprintf("/api/v1/bot/photos/%d/thumbnail", id)
}

// BotAlbumRef identifies an album attached to a photo within the caller's visibility scope.
type BotAlbumRef struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// BotAlbumItem summarizes a visible album along with its date coverage.
type BotAlbumItem struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	PhotoCount  int64  `json:"photo_count"`
	DateMin     string `json:"date_min,omitempty"`
	DateMax     string `json:"date_max,omitempty"`
	IsPublic    bool   `json:"is_public"`
}

// BotPhotoItem holds structured photo metadata and media download URLs (never local file paths).
type BotPhotoItem struct {
	ID           int64         `json:"id"`
	OriginalURL  string        `json:"original_url"`
	ThumbnailURL string        `json:"thumbnail_url"`
	FileName     string        `json:"file_name,omitempty"`
	CameraMake   string        `json:"camera_make,omitempty"`
	CameraModel  string        `json:"camera_model,omitempty"`
	LensModel    string        `json:"lens_model,omitempty"`
	FocalLength  string        `json:"focal_length,omitempty"`
	Aperture     string        `json:"aperture,omitempty"`
	ISO          int32         `json:"iso,omitempty"`
	TakenAt      string        `json:"taken_at,omitempty"`
	Width        int32         `json:"width"`
	Height       int32         `json:"height"`
	Score        float64       `json:"score,omitempty"`
	Albums       []BotAlbumRef `json:"albums,omitempty"`
}

// BotQueryMeta describes execution details and scope bounds for a bot photo query.
type BotQueryMeta struct {
	Scope          string `json:"scope"`
	Strategy       string `json:"strategy"`
	ScopeTotal     int64  `json:"scope_total"`
	VisibleDateMin string `json:"visible_date_min,omitempty"`
	VisibleDateMax string `json:"visible_date_max,omitempty"`
	ElapsedMS      int64  `json:"elapsed_ms"`
}

// BotQueryRequest defines structured inputs for both REST and MCP photo queries.
type BotQueryRequest struct {
	Query         string  `json:"query"`
	From          string  `json:"from"`
	To            string  `json:"to"`
	AlbumID       int64   `json:"album_id"`
	AlbumIDs      []int64 `json:"album_ids"`
	ExcludeIDs    []int64 `json:"exclude_ids"`
	Sort          string  `json:"sort"`
	Limit         int     `json:"limit"`
	MinScore      float64 `json:"min_score"`
	Diversify     *bool   `json:"diversify"`
	IncludeAlbums bool    `json:"include_albums"`
}

// BotQueryResponse wraps candidate photo items and execution metadata.
type BotQueryResponse struct {
	Items []BotPhotoItem `json:"items"`
	Total int            `json:"total"`
	Meta  BotQueryMeta   `json:"meta"`
}

// BotMonthCount aggregates photo counts by YYYY-MM month.
type BotMonthCount struct {
	Month string `json:"month"`
	Count int64  `json:"count"`
}

// BotDatesResponse summarizes photo timeline distribution for a role or album.
type BotDatesResponse struct {
	Scope       string          `json:"scope"`
	Granularity string          `json:"granularity"`
	Total       int64           `json:"total"`
	DateMin     string          `json:"date_min,omitempty"`
	DateMax     string          `json:"date_max,omitempty"`
	Months      []BotMonthCount `json:"months,omitempty"`
	Days        []DateCount     `json:"days,omitempty"`
}

// BotService provides read-only photo retrieval, album discovery, and media streaming for bots.
type BotService struct {
	DB            *gorm.DB
	Cache         *Cache
	SearchSvc     *SearchService
	AlbumSvc      *AlbumService
	PhotoSvc      *PhotoService
	OrigSvc       *OriginalService
	ThumbnailsDir string

	origGate     chan struct{}
	thumbGate    chan struct{}
	albumsFlight flightGroup[[]BotAlbumItem]
}

// NewBotService builds a BotService with process-wide media concurrency gates.
func NewBotService(
	db *gorm.DB,
	cache *Cache,
	searchSvc *SearchService,
	albumSvc *AlbumService,
	photoSvc *PhotoService,
	origSvc *OriginalService,
	thumbnailsDir string,
) *BotService {
	return &BotService{
		DB:            db,
		Cache:         cache,
		SearchSvc:     searchSvc,
		AlbumSvc:      albumSvc,
		PhotoSvc:      photoSvc,
		OrigSvc:       origSvc,
		ThumbnailsDir: thumbnailsDir,
		origGate:      make(chan struct{}, botOrigConcurrency),
		thumbGate:     make(chan struct{}, botThumbConcurrency),
	}
}

// QueryPhotos runs structured semantic or time/album photo retrieval under SQL scope rules.
func (s *BotService) QueryPhotos(ctx context.Context, role, scope string, req BotQueryRequest) (*BotQueryResponse, error) {
	if s == nil || s.SearchSvc == nil {
		return nil, ErrBotUnavailable
	}
	if req.Limit < 0 {
		return nil, ErrBotBadRequest
	}
	limit := req.Limit
	if limit == 0 {
		limit = defaultBotQueryLimit
	} else if limit > maxBotQueryLimit {
		limit = maxBotQueryLimit
	}
	if len(req.ExcludeIDs) > maxBotExcludeIDs {
		return nil, ErrBotBadRequest
	}

	rawAlbums := make([]int64, 0, len(req.AlbumIDs)+1)
	if req.AlbumID > 0 {
		rawAlbums = append(rawAlbums, req.AlbumID)
	}
	rawAlbums = append(rawAlbums, req.AlbumIDs...)
	albumIDs := normalizeIDList(rawAlbums)

	if err := s.ensureAlbumsVisible(role, albumIDs); err != nil {
		return nil, err
	}

	fromTime, toTime, err := ParseSearchDateRange(req.From, req.To)
	if err != nil {
		return nil, err
	}

	diversify := true
	if req.Diversify != nil {
		diversify = *req.Diversify
	}

	searchRes, err := s.SearchSvc.Query(ctx, SearchQuery{
		Query:      req.Query,
		Role:       role,
		AlbumIDs:   albumIDs,
		From:       fromTime,
		To:         toTime,
		ExcludeIDs: req.ExcludeIDs,
		Sort:       req.Sort,
		Limit:      limit,
		MinScore:   req.MinScore,
		Diversify:  diversify,
	})
	if err != nil {
		return nil, err
	}

	var albumsByPhoto map[int64][]BotAlbumRef
	if req.IncludeAlbums && len(searchRes.Items) > 0 {
		ids := make([]int64, len(searchRes.Items))
		for i := range searchRes.Items {
			ids[i] = searchRes.Items[i].ID
		}
		albumsByPhoto, err = s.photoAlbums(ctx, role, ids)
		if err != nil {
			return nil, err
		}
	}

	items := make([]BotPhotoItem, 0, len(searchRes.Items))
	for i := range searchRes.Items {
		it := toBotPhotoItem(&searchRes.Items[i].Photo, searchRes.Items[i].Score)
		if albumsByPhoto != nil {
			it.Albums = albumsByPhoto[it.ID]
		}
		items = append(items, it)
	}

	return &BotQueryResponse{
		Items: items,
		Total: len(items),
		Meta: BotQueryMeta{
			Scope:          scope,
			Strategy:       searchRes.Meta.Strategy,
			ScopeTotal:     searchRes.Meta.ScopeTotal,
			VisibleDateMin: searchRes.Meta.VisibleDateMin,
			VisibleDateMax: searchRes.Meta.VisibleDateMax,
			ElapsedMS:      searchRes.Meta.ElapsedMS,
		},
	}, nil
}

// GetPhoto fetches full EXIF metadata and visible album memberships for one photo.
func (s *BotService) GetPhoto(ctx context.Context, role string, id int64) (*BotPhotoItem, error) {
	if s == nil || s.PhotoSvc == nil {
		return nil, ErrBotUnavailable
	}
	if id <= 0 {
		return nil, ErrBotBadRequest
	}
	if err := s.ensurePhotoVisible(ctx, role, id); err != nil {
		return nil, err
	}

	p, err := s.PhotoSvc.GetPhoto(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBotNotFound
		}
		return nil, err
	}

	item := toBotPhotoItem(p, 0)
	albumsMap, err := s.photoAlbums(ctx, role, []int64{id})
	if err != nil {
		return nil, err
	}
	if refs := albumsMap[id]; len(refs) > 0 {
		item.Albums = refs
	}
	return &item, nil
}

// ListAlbums returns albums visible to role enriched with per-album date bounds.
func (s *BotService) ListAlbums(ctx context.Context, role string) ([]BotAlbumItem, error) {
	if s == nil || s.AlbumSvc == nil {
		return nil, ErrBotUnavailable
	}

	roleScope := ""
	if role == "guest" {
		roleScope = "guest:"
	}
	cacheKey := "cache:bot_albums:" + roleScope

	var cached []BotAlbumItem
	if s.Cache != nil && s.Cache.GetJSON(cacheKey, &cached) {
		return cached, nil
	}

	return s.albumsFlight.Do(cacheKey, func() ([]BotAlbumItem, error) {
		var again []BotAlbumItem
		if s.Cache != nil && s.Cache.GetJSON(cacheKey, &again) {
			return again, nil
		}

		albums, err := s.AlbumSvc.ListAlbums(ctx, role)
		if err != nil {
			return nil, err
		}
		if len(albums) == 0 {
			return []BotAlbumItem{}, nil
		}

		albumIDs := make([]int64, len(albums))
		for i, a := range albums {
			albumIDs[i] = a.ID
		}

		bounds, err := s.albumDateBounds(ctx, albumIDs)
		if err != nil {
			return nil, err
		}

		out := make([]BotAlbumItem, len(albums))
		for i, a := range albums {
			b := bounds[a.ID]
			out[i] = BotAlbumItem{
				ID:          a.ID,
				Title:       a.Title,
				Description: a.Description,
				PhotoCount:  a.PhotoCount,
				DateMin:     b.minDate,
				DateMax:     b.maxDate,
				IsPublic:    a.IsPublic,
			}
		}

		if s.Cache != nil {
			s.Cache.SetJSON(cacheKey, out, TTLAlbums)
		}
		return out, nil
	})
}

// GetDates returns monthly (default) or daily date distribution for visible photos.
func (s *BotService) GetDates(ctx context.Context, role, scope string, albumID int64, granularity string) (*BotDatesResponse, error) {
	if s == nil || s.PhotoSvc == nil {
		return nil, ErrBotUnavailable
	}
	if albumID < 0 {
		return nil, ErrBotBadRequest
	}
	g := strings.ToLower(strings.TrimSpace(granularity))
	if g == "" {
		g = "month"
	}
	if g != "month" && g != "day" {
		return nil, ErrBotBadRequest
	}
	if albumID > 0 {
		if err := s.ensureAlbumsVisible(role, []int64{albumID}); err != nil {
			return nil, err
		}
	}

	days, err := s.PhotoSvc.PhotoDates(ctx, role, albumID)
	if err != nil {
		return nil, err
	}

	resp := &BotDatesResponse{
		Scope:       scope,
		Granularity: g,
	}
	if len(days) == 0 {
		if g == "month" {
			resp.Months = []BotMonthCount{}
		} else {
			resp.Days = []DateCount{}
		}
		return resp, nil
	}

	var total int64
	dateMin, dateMax := days[0].Date, days[0].Date
	for _, d := range days {
		total += d.Count
		if d.Date != "" {
			if dateMin == "" || d.Date < dateMin {
				dateMin = d.Date
			}
			if d.Date > dateMax {
				dateMax = d.Date
			}
		}
	}
	resp.Total = total
	resp.DateMin = dateMin
	resp.DateMax = dateMax

	if g == "day" {
		resp.Days = days
		return resp, nil
	}

	// PhotoDates is ordered DESC by YYYY-MM-DD, so grouping sequentially keeps months DESC.
	months := make([]BotMonthCount, 0, len(days))
	monthIdx := make(map[string]int, len(days)/4+1)
	for _, d := range days {
		m := d.Date
		if len(m) >= 7 {
			m = m[:7]
		}
		if idx, exists := monthIdx[m]; exists {
			months[idx].Count += d.Count
			continue
		}
		monthIdx[m] = len(months)
		months = append(months, BotMonthCount{Month: m, Count: d.Count})
	}
	resp.Months = months
	return resp, nil
}

// PrepareOriginal authorizes access to photo id and returns its path and HTTP Content-Type.
func (s *BotService) PrepareOriginal(ctx context.Context, role string, id int64) (string, string, error) {
	if s == nil || s.PhotoSvc == nil || s.OrigSvc == nil {
		return "", "", ErrBotUnavailable
	}
	if id <= 0 {
		return "", "", ErrBotBadRequest
	}
	if err := s.ensurePhotoVisible(ctx, role, id); err != nil {
		return "", "", err
	}

	p, err := s.PhotoSvc.GetPhoto(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", "", ErrBotNotFound
		}
		return "", "", err
	}

	return p.FilePath, originalContentType(p.FilePath), nil
}

// StreamOriginal writes the web-viewable original photo (extracted preview for RAW) to w.
func (s *BotService) StreamOriginal(ctx context.Context, filePath string, w io.Writer) error {
	if s == nil || s.OrigSvc == nil {
		return ErrBotUnavailable
	}
	if err := acquireGate(ctx, s.origGate); err != nil {
		return err
	}
	defer releaseGate(s.origGate)
	return s.OrigSvc.ServeOriginal(w, filePath)
}

// ReadThumbnail reads {id}.webp and returns raw WebP or transcoded/resized JPEG bytes.
func (s *BotService) ReadThumbnail(ctx context.Context, role string, id int64, format string, maxEdge, quality int) ([]byte, string, error) {
	if s == nil || s.PhotoSvc == nil || s.ThumbnailsDir == "" {
		return nil, "", ErrBotUnavailable
	}
	if id <= 0 {
		return nil, "", ErrBotBadRequest
	}

	fmtNorm := strings.ToLower(strings.TrimSpace(format))
	switch fmtNorm {
	case "", "jpeg", "jpg":
		fmtNorm = "jpeg"
	case "webp":
	default:
		return nil, "", ErrBotBadRequest
	}

	if maxEdge != 0 && (maxEdge < minBotThumbEdge || maxEdge > maxBotThumbEdge) {
		return nil, "", ErrBotBadRequest
	}
	if fmtNorm == "webp" && maxEdge > 0 {
		return nil, "", ErrBotBadRequest
	}
	if quality == 0 {
		quality = defaultBotQuality
	} else if quality < minBotQuality || quality > maxBotQuality {
		return nil, "", ErrBotBadRequest
	}

	if err := s.ensurePhotoVisible(ctx, role, id); err != nil {
		return nil, "", err
	}

	thumbPath := filepath.Join(s.ThumbnailsDir, fmt.Sprintf("%d.webp", id))
	raw, err := os.ReadFile(thumbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", ErrBotNotFound
		}
		return nil, "", err
	}
	if fmtNorm == "webp" {
		return raw, "image/webp", nil
	}

	if err := acquireGate(ctx, s.thumbGate); err != nil {
		return nil, "", err
	}
	defer releaseGate(s.thumbGate)

	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxBotDecodeDim || cfg.Height > maxBotDecodeDim {
		return nil, "", ErrBotBadRequest
	}

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}

	dst := src
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if maxEdge > 0 && (w > maxEdge || h > maxEdge) {
		nw, nh := fitLongEdge(w, h, maxEdge)
		scaled := image.NewRGBA(image.Rect(0, 0, nw, nh))
		xdraw.BiLinear.Scale(scaled, scaled.Bounds(), src, bounds, xdraw.Over, nil)
		dst = scaled
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/jpeg", nil
}

func (s *BotService) ensureAlbumsVisible(role string, albumIDs []int64) error {
	if role != "guest" || len(albumIDs) == 0 {
		return nil
	}
	if s.AlbumSvc == nil {
		return ErrBotUnavailable
	}
	for _, id := range albumIDs {
		exists, public, err := s.AlbumSvc.GetAlbumVisibility(id)
		if err != nil {
			return err
		}
		if !exists || !public {
			return ErrBotForbidden
		}
	}
	return nil
}

func (s *BotService) ensurePhotoVisible(ctx context.Context, role string, id int64) error {
	if role != "guest" {
		return nil
	}
	if s.PhotoSvc == nil {
		return ErrBotUnavailable
	}
	ok, err := s.PhotoSvc.PhotoInPublicAlbum(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrBotForbidden
	}
	return nil
}

func (s *BotService) photoAlbums(ctx context.Context, role string, photoIDs []int64) (map[int64][]BotAlbumRef, error) {
	out := make(map[int64][]BotAlbumRef, len(photoIDs))
	if len(photoIDs) == 0 || s.DB == nil {
		return out, nil
	}

	sql := `SELECT ap.photo_id, a.id AS album_id, a.title
	        FROM album_photos ap
	        JOIN albums a ON a.id = ap.album_id
	        WHERE ap.photo_id IN ?`
	if role == "guest" {
		sql += " AND a.is_public = true"
	}
	sql += " ORDER BY a.sort_order, a.id"

	type row struct {
		PhotoID int64  `gorm:"column:photo_id"`
		AlbumID int64  `gorm:"column:album_id"`
		Title   string `gorm:"column:title"`
	}
	var rows []row
	if err := s.DB.WithContext(ctx).Raw(sql, photoIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.PhotoID] = append(out[r.PhotoID], BotAlbumRef{ID: r.AlbumID, Title: r.Title})
	}
	return out, nil
}

type albumDateSpan struct {
	minDate string
	maxDate string
}

func (s *BotService) albumDateBounds(ctx context.Context, albumIDs []int64) (map[int64]albumDateSpan, error) {
	out := make(map[int64]albumDateSpan, len(albumIDs))
	if len(albumIDs) == 0 || s.DB == nil {
		return out, nil
	}
	type row struct {
		AlbumID int64   `gorm:"column:album_id"`
		DateMin *string `gorm:"column:date_min"`
		DateMax *string `gorm:"column:date_max"`
	}
	var rows []row
	err := s.DB.WithContext(ctx).Raw(
		`SELECT ap.album_id,
		        to_char(MIN(p.taken_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD') AS date_min,
		        to_char(MAX(p.taken_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD') AS date_max
		 FROM album_photos ap
		 JOIN photos p ON p.id = ap.photo_id
		 WHERE ap.album_id IN ? AND p.taken_at IS NOT NULL
		 GROUP BY ap.album_id`,
		albumIDs,
	).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		var span albumDateSpan
		if r.DateMin != nil {
			span.minDate = *r.DateMin
		}
		if r.DateMax != nil {
			span.maxDate = *r.DateMax
		}
		out[r.AlbumID] = span
	}
	return out, nil
}

func toBotPhotoItem(p *model.Photo, score float64) BotPhotoItem {
	var fileName string
	if p.FilePath != "" {
		fileName = filepath.Base(p.FilePath)
	}
	var takenAt string
	if !p.TakenAt.IsZero() {
		takenAt = p.TakenAt.In(cstZone).Format("2006-01-02T15:04:05")
	}
	return BotPhotoItem{
		ID:           p.ID,
		OriginalURL:  BotOriginalURL(p.ID),
		ThumbnailURL: BotThumbnailURL(p.ID),
		FileName:     fileName,
		CameraMake:   p.CameraMake,
		CameraModel:  p.CameraModel,
		LensModel:    p.LensModel,
		FocalLength:  formatBotFocal(p.FocalLength),
		Aperture:     formatBotAperture(p.Aperture),
		ISO:          p.Iso,
		TakenAt:      takenAt,
		Width:        p.Width,
		Height:       p.Height,
		Score:        score,
	}
}

func formatBotFocal(f float64) string {
	if f == 0 {
		return ""
	}
	return strconv.FormatFloat(f, 'f', 0, 64) + "mm"
}

func formatBotAperture(f float64) string {
	if f == 0 {
		return ""
	}
	return "f/" + strconv.FormatFloat(f, 'f', 1, 64)
}

func originalContentType(filePath string) string {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".png":
		return "image/png"
	case ".heic", ".heif", ".hif":
		return "image/heic"
	default:
		return "image/jpeg"
	}
}

func fitLongEdge(w, h, maxEdge int) (int, int) {
	if w >= h {
		nh := (h*maxEdge + w/2) / w
		if nh < 1 {
			nh = 1
		}
		return maxEdge, nh
	}
	nw := (w*maxEdge + h/2) / h
	if nw < 1 {
		nw = 1
	}
	return nw, maxEdge
}

func acquireGate(ctx context.Context, gate chan struct{}) error {
	if gate == nil {
		return nil
	}
	select {
	case gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseGate(gate chan struct{}) {
	if gate == nil {
		return
	}
	<-gate
}
