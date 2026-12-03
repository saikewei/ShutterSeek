package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"gorm.io/gorm"

	"shutterseek/internal/model"
)

// cstZone is Asia/Shanghai (UTC+8, no DST). Photo dates are displayed and
// grouped in local time; month-jump boundaries must parse in this zone too.
var cstZone = time.FixedZone("CST", 8*3600)

// Sentinel errors for album service.
var (
	ErrAlbumNotFound   = errors.New("album not found")
	ErrPhotoNotInAlbum = errors.New("photo not in album")
)

// AlbumService handles album business logic.
type AlbumService struct {
	DB    *gorm.DB
	Cache *Cache

	hookMu       sync.Mutex
	onInvalidate []func()
	listFlight   flightGroup[[]AlbumItem]
}

// NewAlbumService creates a new AlbumService.
func NewAlbumService(db *gorm.DB, cache *Cache) *AlbumService {
	return &AlbumService{DB: db, Cache: cache}
}

// RegisterInvalidateHook registers an in-process callback invoked whenever
// album visibility or membership changes (e.g. to clear the public bitmap).
func (s *AlbumService) RegisterInvalidateHook(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.hookMu.Lock()
	s.onInvalidate = append(s.onInvalidate, fn)
	s.hookMu.Unlock()
}

// InvalidateCaches clears all album-affected caches across roles and invokes
// registered in-process hooks synchronously so visibility revocations take
// effect immediately.
func (s *AlbumService) InvalidateCaches() {
	if s != nil {
		s.hookMu.Lock()
		hooks := append([]func(){}, s.onInvalidate...)
		s.hookMu.Unlock()
		for _, fn := range hooks {
			fn()
		}
	}
	if s == nil || s.Cache == nil {
		return
	}
	s.Cache.DelPatterns("cache:albums*", "cache:bot_albums*", "cache:photo_dates*", "cache:album_dates*",
		"cache:first_page*", "cache:album_photos*",
		KeyTotalPhotos+"*")
}

// AlbumDates 返回相册内日期分布（含缓存与 guest 可见性守卫）。
func (s *AlbumService) AlbumDates(ctx context.Context, role string, id int64) ([]DateCount, error) {
	if role == "guest" {
		exists, public, err := s.GetAlbumVisibility(id)
		if err != nil {
			return nil, err
		}
		if !exists || !public {
			return nil, ErrAlbumNotFound
		}
	}
	roleScope := ""
	if role == "guest" {
		roleScope = "guest:"
	}
	cacheKey := "cache:album_dates:" + roleScope + strconv.FormatInt(id, 10)
	var rows []DateCount
	if s.Cache != nil && s.Cache.GetJSON(cacheKey, &rows) {
		return rows, nil
	}
	if err := s.DB.WithContext(ctx).Raw(
		`SELECT to_char(p.taken_at, 'YYYY-MM-DD') AS date, COUNT(*) AS count
		 FROM photos p
		 JOIN album_photos ap ON ap.photo_id = p.id
		 WHERE ap.album_id = ? AND p.taken_at IS NOT NULL
		 GROUP BY date ORDER BY date DESC`, id,
	).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []DateCount{}
	}
	if s.Cache != nil {
		s.Cache.SetJSON(cacheKey, rows, TTLDates)
	}
	return rows, nil
}

// ListAlbums returns albums visible to role, backed by role-scoped Redis cache
// and singleflight coalescing on misses.
func (s *AlbumService) ListAlbums(ctx context.Context, role string) ([]AlbumItem, error) {
	roleScope := ""
	if role == "guest" {
		roleScope = "guest:"
	}
	cacheKey := "cache:albums:" + roleScope
	var items []AlbumItem
	if s.Cache != nil && s.Cache.GetJSON(cacheKey, &items) {
		return items, nil
	}
	return s.listFlight.Do(cacheKey, func() ([]AlbumItem, error) {
		var cached []AlbumItem
		if s.Cache != nil && s.Cache.GetJSON(cacheKey, &cached) {
			return cached, nil
		}
		var (
			svcItems []AlbumItem
			err      error
		)
		if role == "guest" {
			svcItems, err = s.listAlbums("is_public = true")
		} else {
			svcItems, err = s.listAlbums("")
		}
		if err != nil {
			return nil, err
		}
		if s.Cache != nil {
			s.Cache.SetJSON(cacheKey, svcItems, TTLAlbums)
		}
		return svcItems, nil
	})
}

// ListAlbumPhotosPage returns a page of album photos with guest visibility
// enforcement and first-page caching (only when neither cursor nor month jump
// is set).
func (s *AlbumService) ListAlbumPhotosPage(ctx context.Context, role string, albumID int64, limit int, cursor, month string) (*AlbumPhotoPage, error) {
	if role == "guest" {
		exists, public, err := s.GetAlbumVisibility(albumID)
		if err != nil {
			return nil, err
		}
		if !exists || !public {
			return nil, ErrAlbumNotFound
		}
	}
	var afterTime time.Time
	var afterID int64
	hasCursor := false
	if cursor != "" {
		hasCursor = true
		afterTime, afterID, _ = parseCursor(cursor)
	}
	cacheKey := ""
	if !hasCursor && month == "" {
		roleScope := ""
		if role == "guest" {
			roleScope = "guest:"
		}
		cacheKey = "cache:album_photos:" + roleScope + strconv.FormatInt(albumID, 10) + ":" + strconv.Itoa(limit)
		if s.Cache != nil {
			if data, ok := s.Cache.GetBytes(cacheKey); ok {
				var page AlbumPhotoPage
				if json.Unmarshal(data, &page) == nil {
					return &page, nil
				}
			}
		}
	}
	page, err := s.ListAlbumPhotos(albumID, limit, afterTime, afterID, month)
	if err != nil {
		return nil, err
	}
	if cacheKey != "" && s.Cache != nil {
		if data, err := json.Marshal(page); err == nil {
			s.Cache.SetBytes(cacheKey, data, TTLFirstPage)
		}
	}
	return page, nil
}

// AlbumItem is the API-facing representation of an album.
type AlbumItem struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	CoverURL    string    `json:"cover_url"`
	PhotoCount  int64     `json:"photo_count"`
	SortOrder   int32     `json:"sort_order"`
	IsPublic    bool      `json:"is_public"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AlbumPhotoPage holds a page of photos within an album.
type AlbumPhotoPage struct {
	Photos     []model.Photo
	HeadPhotos []model.Photo
	Total      int64
	HasMore    bool
}

func (s *AlbumService) listAlbums(where string) ([]AlbumItem, error) {
	q := s.DB.Order("sort_order, id")
	if where != "" {
		q = q.Where(where)
	}
	var albums []model.Album
	if err := q.Find(&albums).Error; err != nil {
		return nil, err
	}
	if len(albums) == 0 {
		return []AlbumItem{}, nil
	}

	albumIDs := make([]int64, len(albums))
	needFallbackCover := make([]int64, 0)
	for i, a := range albums {
		albumIDs[i] = a.ID
		if a.CoverPhotoID == nil {
			needFallbackCover = append(needFallbackCover, a.ID)
		}
	}

	// Batch photo counts in one query instead of N per-album COUNT queries.
	type countRow struct {
		AlbumID int64 `gorm:"column:album_id"`
		Cnt     int64 `gorm:"column:cnt"`
	}
	var countRows []countRow
	_ = s.DB.Raw(
		"SELECT album_id, COUNT(*) AS cnt FROM album_photos WHERE album_id IN ? GROUP BY album_id",
		albumIDs,
	).Scan(&countRows).Error
	counts := make(map[int64]int64, len(countRows))
	for _, r := range countRows {
		counts[r.AlbumID] = r.Cnt
	}

	// Batch fallback covers via LATERAL LIMIT 1 index seeks (one SQL roundtrip,
	// avoids scanning all album_photos rows like DISTINCT ON).
	fallbackCovers := make(map[int64]int64, len(needFallbackCover))
	if len(needFallbackCover) > 0 {
		type coverRow struct {
			AlbumID int64 `gorm:"column:album_id"`
			PhotoID int64 `gorm:"column:photo_id"`
		}
		var coverRows []coverRow
		_ = s.DB.Raw(
			`SELECT a.id AS album_id, c.photo_id
			 FROM albums a
			 CROSS JOIN LATERAL (
			   SELECT photo_id
			   FROM album_photos
			   WHERE album_id = a.id
			   ORDER BY sort_order
			   LIMIT 1
			 ) c
			 WHERE a.id IN ?`,
			needFallbackCover,
		).Scan(&coverRows).Error
		for _, r := range coverRows {
			fallbackCovers[r.AlbumID] = r.PhotoID
		}
	}

	items := make([]AlbumItem, len(albums))
	for i, a := range albums {
		var coverURL string
		if a.CoverPhotoID != nil {
			coverURL = ThumbnailURL(*a.CoverPhotoID)
		} else if pid, ok := fallbackCovers[a.ID]; ok {
			coverURL = ThumbnailURL(pid)
		}
		items[i] = AlbumItem{
			ID:          a.ID,
			Title:       a.Title,
			Description: a.Description,
			CoverURL:    coverURL,
			PhotoCount:  counts[a.ID],
			SortOrder:   a.SortOrder,
			IsPublic:    a.IsPublic,
			CreatedAt:   a.CreatedAt,
			UpdatedAt:   a.UpdatedAt,
		}
	}
	return items, nil
}

// GetAlbumVisibility reports whether an album exists and is public.
// Guests may only access albums where public is true.
func (s *AlbumService) GetAlbumVisibility(id int64) (exists bool, public bool, err error) {
	var a model.Album
	if err := s.DB.Select("is_public").First(&a, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, false, nil
		}
		return false, false, err
	}
	return true, a.IsPublic, nil
}

// GetAlbum returns a single album detail.
func (s *AlbumService) GetAlbum(id int64) (*AlbumItem, error) {
	var a model.Album
	if err := s.DB.First(&a, id).Error; err != nil {
		return nil, err
	}

	item := &AlbumItem{
		ID:          a.ID,
		Title:       a.Title,
		Description: a.Description,
		SortOrder:   a.SortOrder,
		IsPublic:    a.IsPublic,
		CreatedAt:   a.CreatedAt,
		UpdatedAt:   a.UpdatedAt,
	}

	var count int64
	s.DB.Model(&model.AlbumPhoto{}).Where("album_id = ?", a.ID).Count(&count)
	item.PhotoCount = count

	item.CoverURL = s.coverURL(a.ID, a.CoverPhotoID)
	return item, nil
}

// ListAlbumPhotos returns a page of photos within an album (cursor-based).
// If month is non-empty, also preloads a few newer (head) photos.
func (s *AlbumService) ListAlbumPhotos(albumID int64, limit int, afterTime time.Time, afterID int64, month string) (*AlbumPhotoPage, error) {
	var total int64
	s.DB.Model(&model.AlbumPhoto{}).Where("album_id = ?", albumID).Count(&total)

	sub := s.DB.Model(&model.AlbumPhoto{}).
		Select("photo_id").
		Where("album_id = ?", albumID)

	q := s.DB.Where("id IN (?)", sub).
		Order("taken_at DESC NULLS LAST, id DESC").
		Limit(limit + 1)

	// Head preload for month jump
	var head []model.Photo
	if month != "" {
		if t, err := time.ParseInLocation("2006-01", month, cstZone); err == nil {
			nextMonth := t.AddDate(0, 1, 0)
			s.DB.Where("id IN (?)", sub).
				Where("taken_at >= ?", nextMonth).
				Order("taken_at ASC, id ASC").Limit(15).
				Find(&head)
			q = q.Where("taken_at < ?", nextMonth)
			// Re-count total for the filtered set
			s.DB.Model(&model.Photo{}).Where("id IN (?)", sub).
				Where("taken_at < ?", nextMonth).Count(&total)
		}
	}

	if !afterTime.IsZero() {
		// taken_at 为 NULL 的照片排在最后（NULLS LAST），而元组比较对 NULL 永远
		// 不成立，必须显式放行；否则这部分照片（如「film」198 张）永远翻不到。
		// 因为它们排在最后，只有非 NULL 部分翻完之后才会真正出现。
		q = q.Where("((taken_at, id) < (?, ?) OR taken_at IS NULL)", afterTime, afterID)
	} else if afterID > 0 {
		q = q.Where("taken_at IS NULL AND id < ?", afterID)
	}

	var photos []model.Photo
	if err := q.Find(&photos).Error; err != nil {
		return nil, err
	}

	hasMore := len(photos) > limit
	if hasMore {
		photos = photos[:limit]
	}

	return &AlbumPhotoPage{Photos: photos, HeadPhotos: head, Total: total, HasMore: hasMore}, nil
}

// ── Mutations ─────────────────────────────────────────

// CreateAlbum creates a new album.
func (s *AlbumService) CreateAlbum(title, description string) (*AlbumItem, error) {
	a := model.Album{Title: title, Description: description}
	if err := s.DB.Create(&a).Error; err != nil {
		return nil, err
	}
	item, err := s.GetAlbum(a.ID)
	if err != nil {
		return nil, err
	}
	s.InvalidateCaches()
	return item, nil
}

// UpdateAlbum updates an album's title, description, cover photo, and/or
// public visibility. Pass nil for fields you don't want to change.
// coverPhotoID: nil = no change, pointer to -1 = clear (auto), pointer to N = set to N.
// isPublic: nil = no change, pointer to true/false = set visibility.
func (s *AlbumService) UpdateAlbum(id int64, title, description *string, coverPhotoID *int64, isPublic *bool) (*AlbumItem, error) {
	tx := s.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	var a model.Album
	if err := tx.First(&a, id).Error; err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAlbumNotFound
		}
		return nil, err
	}

	if title != nil {
		a.Title = *title
	}
	if description != nil {
		a.Description = *description
	}
	if coverPhotoID != nil {
		if *coverPhotoID <= 0 {
			a.CoverPhotoID = nil
		} else {
			var count int64
			tx.Model(&model.AlbumPhoto{}).
				Where("album_id = ? AND photo_id = ?", id, *coverPhotoID).Count(&count)
			if count == 0 {
				tx.Rollback()
				return nil, ErrPhotoNotInAlbum
			}
			a.CoverPhotoID = coverPhotoID
		}
	}
	if isPublic != nil {
		a.IsPublic = *isPublic
	}
	a.UpdatedAt = time.Now()

	if err := tx.Save(&a).Error; err != nil {
		tx.Rollback()
		return nil, err
	}
	if err := tx.Commit().Error; err != nil {
		return nil, err
	}
	item, err := s.GetAlbum(id)
	if err != nil {
		return nil, err
	}
	s.InvalidateCaches()
	return item, nil
}

// DeleteAlbum deletes an album and all its photo associations.
func (s *AlbumService) DeleteAlbum(id int64) error {
	tx := s.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Delete associations first, then the album
	if err := tx.Where("album_id = ?", id).Delete(&model.AlbumPhoto{}).Error; err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Delete(&model.Album{}, id).Error; err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	s.InvalidateCaches()
	return nil
}

// BatchRemovePhotos removes multiple photos from an album in one transaction.
// Returns the number of rows actually removed. If the album cover is among
// the removed photos, the cover is cleared.
func (s *AlbumService) BatchRemovePhotos(albumID int64, photoIDs []int64) (int64, error) {
	tx := s.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	var a model.Album
	if err := tx.First(&a, albumID).Error; err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, ErrAlbumNotFound
		}
		return 0, err
	}

	res := tx.Where("album_id = ? AND photo_id IN ?", albumID, photoIDs).
		Delete(&model.AlbumPhoto{})
	if res.Error != nil {
		tx.Rollback()
		return 0, res.Error
	}
	removed := res.RowsAffected

	// If the cover photo was among the removed, clear it
	if a.CoverPhotoID != nil {
		for _, pid := range photoIDs {
			if *a.CoverPhotoID == pid {
				a.CoverPhotoID = nil
				tx.Save(&a)
				break
			}
		}
	}

	if err := tx.Commit().Error; err != nil {
		return 0, err
	}
	s.InvalidateCaches()
	return removed, nil
}

// RemoveAlbumPhoto removes a single photo from an album.
func (s *AlbumService) RemoveAlbumPhoto(albumID, photoID int64) error {
	tx := s.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	res := tx.Where("album_id = ? AND photo_id = ?", albumID, photoID).
		Delete(&model.AlbumPhoto{})
	if res.Error != nil {
		tx.Rollback()
		return res.Error
	}
	if res.RowsAffected == 0 {
		tx.Rollback()
		return ErrPhotoNotInAlbum
	}

	// If the removed photo was the cover, clear it
	var a model.Album
	if err := tx.First(&a, albumID).Error; err == nil {
		if a.CoverPhotoID != nil && *a.CoverPhotoID == photoID {
			a.CoverPhotoID = nil
			tx.Save(&a)
		}
	}

	if err := tx.Commit().Error; err != nil {
		return err
	}
	s.InvalidateCaches()
	return nil
}

// BatchAddResult reports how many photos were added vs skipped.
type BatchAddResult struct {
	Added   int64
	Skipped int64
}

// BatchAddPhotos adds photos to an album, skipping those that already exist.
func (s *AlbumService) BatchAddPhotos(albumID int64, photoIDs []int64) (*BatchAddResult, error) {
	tx := s.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Verify album exists
	var a model.Album
	if err := tx.First(&a, albumID).Error; err != nil {
		tx.Rollback()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAlbumNotFound
		}
		return nil, err
	}

	var added, skipped int64
	for _, pid := range photoIDs {
		ap := model.AlbumPhoto{AlbumID: albumID, PhotoID: pid, AddedAt: time.Now()}
		res := tx.Where("album_id = ? AND photo_id = ?", albumID, pid).FirstOrCreate(&ap)
		if res.Error != nil {
			tx.Rollback()
			return nil, res.Error
		}
		if res.RowsAffected > 0 {
			added++
		} else {
			skipped++
		}
	}

	if err := tx.Commit().Error; err != nil {
		return nil, err
	}
	s.InvalidateCaches()
	return &BatchAddResult{Added: added, Skipped: skipped}, nil
}

// GetPhotoAlbumIDs returns the album IDs each photo belongs to.
func (s *AlbumService) GetPhotoAlbumIDs(photoIDs []int64) (map[int64][]int64, error) {
	if len(photoIDs) == 0 {
		return nil, nil
	}

	var rows []model.AlbumPhoto
	if err := s.DB.Where("photo_id IN ?", photoIDs).Find(&rows).Error; err != nil {
		return nil, err
	}

	result := make(map[int64][]int64)
	for _, r := range rows {
		result[r.PhotoID] = append(result[r.PhotoID], r.AlbumID)
	}
	return result, nil
}

// coverURL returns the thumbnail URL for the cover photo.
// If coverID is nil, picks the first photo in the album by sort_order.
func (s *AlbumService) coverURL(albumID int64, coverID *int64) string {
	if coverID == nil {
		var ap model.AlbumPhoto
		if err := s.DB.Where("album_id = ?", albumID).
			Order("sort_order").First(&ap).Error; err == nil {
			coverID = &ap.PhotoID
		}
	}
	if coverID == nil {
		return ""
	}
	return ThumbnailURL(*coverID)
}
