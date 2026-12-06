package importtelegramchannel

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/gotd/td/tg"
	"golang.org/x/sync/errgroup"

	"trip2g/internal/db"
	graphmodel "trip2g/internal/graph/model"
	"trip2g/internal/logger"
	"trip2g/internal/model"
	"trip2g/internal/tgtd"
)

const (
	fetchBatchSize = 100
	pushBatchSize  = 10
	assetWorkers   = 5
)

type Env interface {
	Logger() logger.Logger
	GetTelegramAccountByID(ctx context.Context, id int64) (db.TelegramAccount, error)
	TelegramClientForAccount(account db.TelegramAccount) *tgtd.Client
	DecryptData(ciphertext []byte) ([]byte, error)
	LatestNoteViews() *model.NoteViews
	// PushNotes saves notes to the database.
	PushNotes(ctx context.Context, input graphmodel.PushNotesInput) (graphmodel.PushNotesOrErrorPayload, error)
	// UploadNoteAsset uploads an asset for a note.
	UploadNoteAsset(ctx context.Context, input graphmodel.UploadNoteAssetInput) (graphmodel.UploadNoteAssetOrErrorPayload, error)
	ListTelegramPublishedMessages(ctx context.Context) ([]db.ListTelegramPublishedMessagesRow, error)
}

type Result struct {
	ImportedCount int
	AssetsCount   int
	Errors        []string
}

// messageGroup represents a single post (may contain multiple messages if it's a media group).
type messageGroup struct {
	primaryMsg *tg.Message   // First message in group (has text/caption)
	allMsgs    []*tg.Message // All messages in the group
}

// messageInfo stores pre-computed info for two-pass processing.
type messageInfo struct {
	group    *messageGroup
	title    string
	filename string
	skip     bool
}

// groupMessagesByMediaGroup groups messages by GroupedID into logical posts.
func groupMessagesByMediaGroup(messages []*tg.Message) []*messageGroup {
	// Map groupedID -> messages
	groupMap := make(map[int64][]*tg.Message)
	var ungrouped []*tg.Message

	for _, msg := range messages {
		groupedID, ok := msg.GetGroupedID()
		if ok && groupedID != 0 {
			groupMap[groupedID] = append(groupMap[groupedID], msg)
		} else {
			ungrouped = append(ungrouped, msg)
		}
	}

	var result []*messageGroup

	// Add grouped messages
	for _, msgs := range groupMap {
		// Find primary message (one with text, or first one)
		var primary *tg.Message
		for _, m := range msgs {
			if m.Message != "" {
				primary = m
				break
			}
		}
		if primary == nil {
			primary = msgs[0]
		}

		result = append(result, &messageGroup{
			primaryMsg: primary,
			allMsgs:    msgs,
		})
	}

	// Add ungrouped messages
	for _, msg := range ungrouped {
		result = append(result, &messageGroup{
			primaryMsg: msg,
			allMsgs:    []*tg.Message{msg},
		})
	}

	return result
}

// sortGroupsByID sorts groups by primary message ID (descending - newest first).
func sortGroupsByID(groups []*messageGroup) {
	sort.Slice(groups, func(i, j int) bool {
		return groups[i].primaryMsg.ID > groups[j].primaryMsg.ID
	})
}

// existingNotes is what the vault already holds for the channel being imported.
type existingNotes struct {
	imported  map[string]*model.NoteView // model.FormatImportKey -> note imported earlier
	published map[int]*model.NoteView    // message ID -> note trip2g published it from
	byPath    map[string]*model.NoteView
}

// publishedNotesByMessageID keeps the published messages that belong to channelID
// and whose source note still exists. Chat IDs are compared through
// model.NormalizeTelegramChatID, so the bot form (-100…) and the bare channel ID match.
func publishedNotesByMessageID(
	rows []db.ListTelegramPublishedMessagesRow,
	channelID int64,
	notesByPath map[string]*model.NoteView,
) map[int]*model.NoteView {
	channel := model.NormalizeTelegramChatID(channelID)
	result := make(map[int]*model.NoteView)
	for _, row := range rows {
		if model.NormalizeTelegramChatID(row.TelegramChatID) != channel {
			continue
		}
		note, ok := notesByPath[row.NotePath]
		if !ok {
			continue
		}
		result[int(row.MessageID)] = note
	}
	return result
}

// publishedSource returns the note a group was published from.
// Any message of a media group may be the one recorded at send time.
func (e existingNotes) publishedSource(group *messageGroup) (*model.NoteView, bool) {
	for _, m := range group.allMsgs {
		note, ok := e.published[m.ID]
		if ok {
			return note, true
		}
	}
	return nil, false
}

// planImport orders the groups, picks a filename for each one, decides which are skipped
// and builds postMap (message ID -> wikilink target) for link resolution.
// A group trip2g published from a note is always skipped and links point to that note.
func planImport(
	log logger.Logger,
	groups []*messageGroup,
	params model.ImportTelegramChannelParams,
	existing existingNotes,
) ([]messageInfo, map[string]string) {
	// Partition: not-imported first, then already-imported or published (both newest to oldest)
	var notImported, alreadyImported []*messageGroup
	alreadyImportedSet := make(map[int]bool) // primaryMsg.ID -> true
	for _, g := range groups {
		key := model.FormatImportKey(params.ChannelID, g.primaryMsg.ID)
		_, imported := existing.imported[key]
		_, published := existing.publishedSource(g)
		if imported || published {
			alreadyImported = append(alreadyImported, g)
			alreadyImportedSet[g.primaryMsg.ID] = true
		} else {
			notImported = append(notImported, g)
		}
	}
	ordered := make([]*messageGroup, 0, len(notImported)+len(alreadyImported))
	ordered = append(ordered, notImported...)
	ordered = append(ordered, alreadyImported...)
	log.Info("partitioned groups",
		"notImported", len(notImported),
		"alreadyImported", len(alreadyImported),
		"published", len(existing.published),
		"skipExists", params.SkipExists)

	usedFilenames := make(map[string]bool)
	postMap := make(map[string]string)
	messageInfos := make([]messageInfo, len(ordered))

	for i, group := range ordered {
		msg := group.primaryMsg

		source, published := existing.publishedSource(group)
		if published {
			target := strings.TrimSuffix(source.Path, ".md")
			for _, m := range group.allMsgs {
				postMap[strconv.Itoa(m.ID)] = target
			}
			messageInfos[i] = messageInfo{
				group: group,
				title: target,
				skip:  true,
			}
			log.Debug("skipping message - published from a note", "path", source.Path, "msgID", msg.ID)
			continue
		}

		// Convert and extract title from primary message
		markdown := tgtd.Convert(msg)
		title := extractTitle(markdown)
		if title == "" {
			title = fmt.Sprintf("message-%d", msg.ID)
		}

		// Generate unique filename
		filename := generateFilename(title, msg.ID, usedFilenames)
		usedFilenames[filename] = true

		// Store in postMap for wikilink resolution (all message IDs in group point to same note)
		titleWithoutExt := strings.TrimSuffix(filename, ".md")
		for _, m := range group.allMsgs {
			postMap[strconv.Itoa(m.ID)] = titleWithoutExt
		}

		// Skip if already imported and skipExists is enabled
		shouldSkip := params.SkipExists && alreadyImportedSet[msg.ID]

		// Check override protection: if note with this path exists, check if it allows override
		if !shouldSkip {
			notePath := fmt.Sprintf("%s/%s", params.BasePath, filename)
			if existingNote, exists := existing.byPath[notePath]; exists {
				if !existingNote.ExtractTelegramImportAllowOverride() {
					// Note exists and doesn't allow override - skip to protect user content
					shouldSkip = true
					log.Debug("skipping note - override not allowed", "path", notePath, "msgID", msg.ID)
				}
			}
		}

		messageInfos[i] = messageInfo{
			group:    group,
			title:    titleWithoutExt,
			filename: filename,
			skip:     shouldSkip,
		}
	}

	return messageInfos, postMap
}

//nolint:gocognit,gocyclo,cyclop,funlen // complex import logic with multiple processing stages
func Resolve(ctx context.Context, env Env, params model.ImportTelegramChannelParams) error {
	log := logger.WithPrefix(env.Logger(), "importtelegramchannel:")

	result := &Result{
		Errors: []string{},
	}

	// Get telegram account
	account, err := env.GetTelegramAccountByID(ctx, params.AccountID)
	if err != nil {
		return fmt.Errorf("failed to get telegram account: %w", err)
	}

	// Decrypt session data
	sessionData, err := env.DecryptData(account.SessionData)
	if err != nil {
		return fmt.Errorf("failed to decrypt session data: %w", err)
	}

	tgClient := env.TelegramClientForAccount(account)

	// Build map of existing imported notes
	nvs := env.LatestNoteViews()
	importedNotes := model.BuildImportedNotesMap(nvs)

	// Build map of notes by path for override protection check
	notesByPath := make(map[string]*model.NoteView)
	for _, note := range nvs.List {
		notesByPath[note.Path] = note
	}

	published, err := env.ListTelegramPublishedMessages(ctx)
	if err != nil {
		return fmt.Errorf("failed to list published telegram messages: %w", err)
	}

	log.Info("loaded existing notes", "count", len(importedNotes), "published", len(published))

	// PHASE 1: Fetch ALL messages (metadata only, no media download)
	var allMessages []*tg.Message

	err = tgClient.RunWithAPI(ctx, sessionData, func(ctx context.Context, api *tg.Client) error {
		offsetID := 0

		for {
			msgResult, fetchErr := tgClient.GetChannelMessagesWithAPI(ctx, api, tgtd.GetChannelMessagesParams{
				ChannelID: params.ChannelID,
				Limit:     fetchBatchSize,
				OffsetID:  offsetID,
			})
			if fetchErr != nil {
				return fmt.Errorf("failed to fetch messages: %w", fetchErr)
			}

			if len(msgResult.Messages) == 0 {
				break
			}

			allMessages = append(allMessages, msgResult.Messages...)
			log.Info("fetched messages batch", "count", len(msgResult.Messages), "total", len(allMessages))

			offsetID = msgResult.Messages[len(msgResult.Messages)-1].ID

			if !msgResult.HasMore {
				break
			}
		}

		log.Info("total messages fetched", "count", len(allMessages))
		return nil
	})

	if err != nil {
		return fmt.Errorf("telegram API error: %w", err)
	}

	// Group messages by media group
	groups := groupMessagesByMediaGroup(allMessages)
	log.Info("grouped messages", "totalMessages", len(allMessages), "groups", len(groups))

	// Sort groups by primary message ID (descending, newest first)
	sortGroupsByID(groups)

	existing := existingNotes{
		imported:  importedNotes,
		published: publishedNotesByMessageID(published, params.ChannelID, notesByPath),
		byPath:    notesByPath,
	}
	messageInfos, postMap := planImport(log, groups, params, existing)

	log.Info("phase 2 complete", "postMapSize", len(postMap), "toProcess", len(groups))

	// Generate _index.md with navigation (oldest first for chronological reading)
	indexContent := generateIndexContent(messageInfos)
	indexPath := fmt.Sprintf("%s/_index.md", params.BasePath)

	indexPayload, indexErr := env.PushNotes(ctx, graphmodel.PushNotesInput{
		Partial: true,
		Updates: []graphmodel.PushNoteInput{
			{Path: indexPath, Content: indexContent},
		},
	})
	if indexErr != nil {
		log.Warn("failed to push _index.md", "error", indexErr)
	} else if errPayload, ok := indexPayload.(*graphmodel.ErrorPayload); ok {
		log.Warn("failed to push _index.md", "error", errPayload.Message)
	} else {
		log.Info("created _index.md", "path", indexPath)
	}

	// PHASE 3: Create notes with full postMap (wikilinks resolved) and upload assets
	assetsDir := fmt.Sprintf("%s/assets", params.BasePath)

	// Create emoji cache for this import session
	emojiCache := NewEmojiCache()
	defer emojiCache.Cleanup()

	// Count items to process (for determining last batch)
	toProcessCount := 0
	for _, info := range messageInfos {
		if !info.skip {
			toProcessCount++
		}
	}

	// Process in batches
	var batch []preparedNote
	processedCount := 0

	flushBatch := func(isLastBatch bool) error {
		if len(batch) == 0 {
			return nil
		}

		// Determine if we should rebuild index
		shouldRebuildIndex := (result.ImportedCount+len(batch))%50 < len(batch) || isLastBatch

		// Build push input with all notes in batch
		updates := make([]graphmodel.PushNoteInput, len(batch))
		for i, note := range batch {
			updates[i] = graphmodel.PushNoteInput{
				Path:    note.path,
				Content: note.content,
			}
		}

		pushInput := graphmodel.PushNotesInput{
			Partial: !shouldRebuildIndex,
			Updates: updates,
		}

		if shouldRebuildIndex {
			log.Info("will rebuild search index", "batchSize", len(batch), "totalImported", result.ImportedCount+len(batch))
		}

		log.Info("pushing batch", "size", len(batch))
		payload, pushErr := env.PushNotes(ctx, pushInput)
		if pushErr != nil {
			errMsg := fmt.Sprintf("failed to push batch: %v", pushErr)
			result.Errors = append(result.Errors, errMsg)
			log.Warn(errMsg)
			// Cleanup all media in batch (except cached emoji assets)
			for _, note := range batch {
				for _, asset := range note.assets {
					if !asset.cached {
						asset.media.Cleanup()
					}
				}
			}
			batch = nil
			return nil
		}

		switch p := payload.(type) {
		case *graphmodel.ErrorPayload:
			errMsg := fmt.Sprintf("push batch error: %s", p.Message)
			result.Errors = append(result.Errors, errMsg)
			log.Warn(errMsg)
			// Cleanup all media in batch (except cached emoji assets)
			for _, note := range batch {
				for _, asset := range note.assets {
					if !asset.cached {
						asset.media.Cleanup()
					}
				}
			}
		case *graphmodel.PushNotesPayload:
			// Build path -> noteID map
			noteIDByPath := make(map[string]int64)
			for _, n := range p.Notes {
				noteIDByPath[n.Path] = n.ID
			}

			// Collect all assets to upload with their note IDs
			type assetUploadJob struct {
				noteID int64
				asset  assetInfo
			}
			var jobs []assetUploadJob

			for _, note := range batch {
				noteID, ok := noteIDByPath[note.path]
				if !ok {
					log.Warn("note not found in response", "path", note.path)
					for _, asset := range note.assets {
						if !asset.cached {
							asset.media.Cleanup()
						}
					}
					continue
				}

				for _, asset := range note.assets {
					jobs = append(jobs, assetUploadJob{noteID: noteID, asset: asset})
				}
				result.ImportedCount++
			}

			// Upload assets in parallel
			if len(jobs) > 0 {
				log.Info("uploading assets", "count", len(jobs), "workers", assetWorkers)
				uploadStart := time.Now()

				var mu sync.Mutex
				g, gctx := errgroup.WithContext(ctx)
				g.SetLimit(assetWorkers)

				for _, job := range jobs {
					g.Go(func() error {
						uploadErr := uploadAsset(gctx, env, log, job.noteID, job.asset)
						if !job.asset.cached {
							job.asset.media.Cleanup()
						}

						mu.Lock()
						defer mu.Unlock()

						if uploadErr != nil {
							errMsg := fmt.Sprintf("failed to upload asset %s: %v", job.asset.filename, uploadErr)
							result.Errors = append(result.Errors, errMsg)
							log.Warn(errMsg)
						} else {
							result.AssetsCount++
						}
						return nil // don't fail the group on asset errors
					})
				}
				err = g.Wait()
				if err != nil {
					return fmt.Errorf("failed to upload assets: %w", err)
				}

				log.Info("assets uploaded", "count", result.AssetsCount, "duration", time.Since(uploadStart).Round(time.Millisecond))
			}
		}

		batch = nil
		return nil
	}

	for _, info := range messageInfos {
		if info.skip {
			continue
		}
		processedCount++
		isLast := processedCount == toProcessCount

		msg := info.group.primaryMsg

		// Log progress every 10 notes
		if processedCount%10 == 1 || processedCount == toProcessCount {
			log.Info("processing", "progress", fmt.Sprintf("%d/%d", processedCount, toProcessCount), "msgID", msg.ID)
		}

		// Collect media info for all messages in the group
		var groupMediaInfo []tgtd.MediaInfo
		for _, m := range info.group.allMsgs {
			mediaInfo := tgtd.GetMessageMediaInfo(m)
			groupMediaInfo = append(groupMediaInfo, mediaInfo...)
		}

		// Download media if enabled
		var groupMedia []tgtd.DownloadedMedia
		if params.WithMedia && len(groupMediaInfo) > 0 {
			downloadStart := time.Now()
			var totalSize int64
			downloadErr := tgClient.RunWithAPI(ctx, sessionData, func(ctx context.Context, api *tg.Client) error {
				for _, m := range info.group.allMsgs {
					if m.Media == nil {
						continue
					}
					media, downloadErr := tgtd.DownloadMessageMedia(ctx, api, m)
					if downloadErr != nil {
						log.Warn("failed to download media", "msgID", m.ID, "error", downloadErr)
						continue
					}
					for _, med := range media {
						totalSize += med.Size
					}
					groupMedia = append(groupMedia, media...)
				}
				return nil
			})
			if downloadErr != nil {
				log.Warn("failed to download media for group", "msgID", msg.ID, "error", downloadErr)
			} else if len(groupMedia) > 0 {
				log.Info("downloaded media",
					"msgID", msg.ID,
					"count", len(groupMedia),
					"totalSize", formatBytes(totalSize),
					"duration", time.Since(downloadStart).Round(time.Millisecond))
			}
		}

		// Convert message to markdown
		markdown := tgtd.Convert(msg)

		// Replace telegram links with wikilinks
		markdown = replaceTelegramLinks(markdown, postMap)

		// Download custom emojis and replace URLs with local paths (always, regardless of WithMedia)
		var emojiAssets []assetInfo
		emojiMap, emojiMediaList := downloadAllCustomEmojis(ctx, markdown, emojiCache)
		if len(emojiMap) > 0 {
			// Replace URLs in markdown
			markdown = replaceCustomEmojiURLs(markdown, emojiMap)

			// Prepare emoji assets for upload
			for _, media := range emojiMediaList {
				relativePath := fmt.Sprintf("./assets/%s", media.Filename)
				absolutePath := fmt.Sprintf("/%s/%s", assetsDir, media.Filename)

				emojiAssets = append(emojiAssets, assetInfo{
					media:        media,
					relativePath: relativePath,
					absolutePath: absolutePath,
					filename:     media.Filename,
					cached:       true, // owned by emojiCache, don't cleanup individually
				})
			}
			log.Debug("downloaded custom emojis", "msgID", msg.ID, "count", len(emojiMap))
		}

		// Build asset links and prepare filenames
		var assetLinks []string
		var assets []assetInfo

		if params.WithMedia {
			// Use downloaded media for links and uploads
			for idx, media := range groupMedia {
				ext := filepath.Ext(media.Filename)
				assetFilename := fmt.Sprintf("%d_%d%s", msg.ID, idx, ext)
				relativePath := fmt.Sprintf("./assets/%s", assetFilename)
				absolutePath := fmt.Sprintf("/%s/%s", assetsDir, assetFilename)

				assets = append(assets, assetInfo{
					media:        &groupMedia[idx],
					relativePath: relativePath,
					absolutePath: absolutePath,
					filename:     assetFilename,
				})

				assetLinks = append(assetLinks, fmt.Sprintf("![[%s]]", relativePath))
			}
		} else {
			// Use media info for links only (placeholder wikilinks without uploading)
			for idx, mediaInfo := range groupMediaInfo {
				ext := filepath.Ext(mediaInfo.Filename)
				assetFilename := fmt.Sprintf("%d_%d%s", msg.ID, idx, ext)
				relativePath := fmt.Sprintf("./assets/%s", assetFilename)

				assetLinks = append(assetLinks, fmt.Sprintf("![[%s]]", relativePath))
			}
		}

		// Add emoji assets to the upload list
		assets = append(assets, emojiAssets...)

		// Prepend asset links to markdown
		if len(assetLinks) > 0 {
			assetSection := strings.Join(assetLinks, "\n") + "\n\n"
			markdown = assetSection + markdown
		}

		// Generate frontmatter and full content
		frontmatter := generateFrontmatter(params.ChannelID, msg)
		content := frontmatter + markdown
		notePath := fmt.Sprintf("%s/%s", params.BasePath, info.filename)

		// Add to batch
		batch = append(batch, preparedNote{
			path:    notePath,
			content: content,
			assets:  assets,
			msgID:   msg.ID,
		})

		// Flush batch if full or last
		if len(batch) >= pushBatchSize || isLast {
			flushErr := flushBatch(isLast)
			if flushErr != nil {
				return flushErr
			}
		}
	}

	log.Info("import completed",
		"imported", result.ImportedCount,
		"assets", result.AssetsCount,
		"errors", len(result.Errors))

	return nil
}

type assetInfo struct {
	media        *tgtd.DownloadedMedia
	relativePath string // "./assets/filename"
	absolutePath string
	filename     string
	cached       bool // if true, media is owned by cache and should not be cleaned up
}

// preparedNote holds all data needed to push a note and upload its assets.
type preparedNote struct {
	path    string
	content string
	assets  []assetInfo
	msgID   int
}

func uploadAsset(ctx context.Context, env Env, log logger.Logger, noteID int64, asset assetInfo) error {
	// Open temp file for reading
	file, err := asset.media.Open()
	if err != nil {
		return fmt.Errorf("failed to open temp file: %w", err)
	}
	defer file.Close()

	input := graphmodel.UploadNoteAssetInput{
		Partial:      true,
		SkipPrepare:  true, // Skip PrepareLatestNotes during batch import to avoid race conditions
		NoteID:       noteID,
		Path:         asset.relativePath,
		Sha256Hash:   asset.media.Sha256Hash,
		AbsolutePath: asset.absolutePath,
		File: graphql.Upload{
			File:        file,
			Filename:    asset.filename,
			Size:        asset.media.Size,
			ContentType: asset.media.MimeType,
		},
	}

	payload, err := env.UploadNoteAsset(ctx, input)
	if err != nil {
		return fmt.Errorf("upload failed: %w", err)
	}

	switch p := payload.(type) {
	case *graphmodel.ErrorPayload:
		return fmt.Errorf("upload error: %s", p.Message)
	case *graphmodel.UploadNoteAssetPayload:
		if p.UploadSkipped {
			log.Debug("asset upload skipped (already exists)", "path", asset.relativePath)
		}
	}

	return nil
}

func generateFrontmatter(channelID int64, msg *tg.Message) string {
	publishAt := time.Unix(int64(msg.Date), 0).Format(time.RFC3339)
	messageLink := fmt.Sprintf("https://t.me/c/%d/%d", channelID, msg.ID)

	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString(fmt.Sprintf("telegram_publish_channel_id: \"%d\"\n", channelID))
	sb.WriteString(fmt.Sprintf("telegram_publish_message_id: %d\n", msg.ID))
	sb.WriteString(fmt.Sprintf("telegram_publish_message_link: %s\n", messageLink))
	sb.WriteString(fmt.Sprintf("telegram_publish_at: %s\n", publishAt))
	sb.WriteString("telegram_import_allow_override: true\n")
	sb.WriteString("---\n\n")
	return sb.String()
}

func formatBytes(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

// generateIndexContent creates _index.md content with navigation links.
// Format: {date & time truncated to hour}\n[[{title}]]\n\n
// Sorted chronologically (oldest first).
func generateIndexContent(infos []messageInfo) string {
	// Copy and sort by message date (oldest first)
	sorted := make([]messageInfo, len(infos))
	copy(sorted, infos)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].group.primaryMsg.Date < sorted[j].group.primaryMsg.Date
	})

	var sb strings.Builder
	for _, info := range sorted {
		msg := info.group.primaryMsg
		// Truncate to hour
		t := time.Unix(int64(msg.Date), 0)
		dateStr := t.Format("2006-01-02 15:00")

		sb.WriteString(dateStr)
		sb.WriteString("\n")
		sb.WriteString(fmt.Sprintf("[[%s]]", info.title))
		sb.WriteString("\n\n")
	}

	return sb.String()
}
