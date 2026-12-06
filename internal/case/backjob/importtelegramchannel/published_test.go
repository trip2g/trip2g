package importtelegramchannel

import (
	"testing"

	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"

	"trip2g/internal/db"
	"trip2g/internal/logger"
	"trip2g/internal/model"
)

const testChannelID = int64(1234567890)

func textMsg(id int, text string) *tg.Message {
	return &tg.Message{ID: id, Message: text}
}

func albumMsg(id int, groupedID int64, text string) *tg.Message {
	msg := &tg.Message{ID: id, Message: text}
	msg.SetGroupedID(groupedID)
	return msg
}

func TestPublishedNotesByMessageID(t *testing.T) {
	notesByPath := map[string]*model.NoteView{
		"blog/bot.md":     {Path: "blog/bot.md"},
		"blog/account.md": {Path: "blog/account.md"},
		"blog/other.md":   {Path: "blog/other.md"},
	}
	rows := []db.ListTelegramPublishedMessagesRow{
		{TelegramChatID: -1001234567890, MessageID: 10, NotePath: "blog/bot.md"},
		{TelegramChatID: 1234567890, MessageID: 11, NotePath: "blog/account.md"},
		{TelegramChatID: -1009999999999, MessageID: 12, NotePath: "blog/other.md"},
		{TelegramChatID: 1234567890, MessageID: 13, NotePath: "blog/deleted.md"},
	}

	for _, channelID := range []int64{testChannelID, -1001234567890} {
		got := publishedNotesByMessageID(rows, channelID, notesByPath)

		paths := make(map[int]string)
		for id, note := range got {
			paths[id] = note.Path
		}
		expected := map[int]string{
			10: "blog/bot.md",
			11: "blog/account.md",
		}
		require.Equal(t, expected, paths, "channelID %d", channelID)
	}
}

func TestPlanImportSkipsPublishedPosts(t *testing.T) {
	notesByPath := map[string]*model.NoteView{
		"blog/bot.md":     {Path: "blog/bot.md"},
		"blog/account.md": {Path: "blog/account.md"},
		"blog/album.md":   {Path: "blog/album.md"},
		"blog/album2.md":  {Path: "blog/album2.md"},
	}
	rows := []db.ListTelegramPublishedMessagesRow{
		{TelegramChatID: -1001234567890, MessageID: 10, NotePath: "blog/bot.md"},
		{TelegramChatID: 1234567890, MessageID: 11, NotePath: "blog/account.md"},
		{TelegramChatID: -1001234567890, MessageID: 20, NotePath: "blog/album.md"},
		{TelegramChatID: 1234567890, MessageID: 30, NotePath: "blog/album2.md"},
		{TelegramChatID: -1009999999999, MessageID: 40, NotePath: "blog/bot.md"},
	}

	messages := []*tg.Message{
		textMsg(10, "Bot post"),
		textMsg(11, "Account post"),
		albumMsg(20, 777, "Album post"),
		albumMsg(21, 777, ""),
		albumMsg(22, 777, ""),
		albumMsg(30, 888, ""),
		albumMsg(31, 888, "Album with caption on second"),
		textMsg(40, "Fresh post"),
	}

	tests := []struct {
		name       string
		skipExists bool
	}{
		{name: "skipExists=true", skipExists: true},
		{name: "skipExists=false", skipExists: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groups := groupMessagesByMediaGroup(messages)
			sortGroupsByID(groups)

			params := model.ImportTelegramChannelParams{
				ChannelID:  testChannelID,
				BasePath:   "imported",
				SkipExists: tt.skipExists,
			}
			existing := existingNotes{
				imported:  map[string]*model.NoteView{},
				published: publishedNotesByMessageID(rows, params.ChannelID, notesByPath),
				byPath:    notesByPath,
			}

			infos, postMap := planImport(&logger.DummyLogger{}, groups, params, existing)

			type plan struct {
				title    string
				filename string
				skip     bool
			}
			got := make(map[int]plan)
			for _, info := range infos {
				got[info.group.primaryMsg.ID] = plan{title: info.title, filename: info.filename, skip: info.skip}
			}

			expected := map[int]plan{
				10: {title: "blog/bot", skip: true},
				11: {title: "blog/account", skip: true},
				20: {title: "blog/album", skip: true},
				31: {title: "blog/album2", skip: true},
				40: {title: "Fresh post", filename: "Fresh post.md"},
			}
			require.Equal(t, expected, got)

			expectedPostMap := map[string]string{
				"10": "blog/bot",
				"11": "blog/account",
				"20": "blog/album",
				"21": "blog/album",
				"22": "blog/album",
				"30": "blog/album2",
				"31": "blog/album2",
				"40": "Fresh post",
			}
			require.Equal(t, expectedPostMap, postMap)

			content := "See [the bot post](https://t.me/c/1234567890/10) " +
				"and [photos](https://t.me/c/1234567890/21)"
			expectedContent := "See [[blog/bot|the bot post]] and [[blog/album|photos]]"
			require.Equal(t, expectedContent, replaceTelegramLinks(content, postMap))
		})
	}
}
