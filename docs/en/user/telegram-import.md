---
title: "Import from Telegram"
free: true
lang: en
lang_redirect: "[[ru/user/Импорт из Telegram]]"
---

trip2g can import posts from a Telegram channel and turn each one into an Obsidian note. Run the import once to pull in your entire channel archive, then run it again later to pick up new posts — already-imported posts are skipped automatically.

### What gets imported

**Text:**
- Formatting is preserved: bold, italic, links
- Custom emoji are converted to Obsidian-compatible format

**Media** (only with **With Media** on, which is off by default):
- Photos, videos and files are downloaded into the `assets/` folder next to the notes and embedded at the top of the note
- An album becomes one note with all its media

**Links between posts:**
- Links to other posts in the channel become wikilinks
- This works in both directions — a post can link to a later post and the link still resolves

### How it works

```mermaid
flowchart TD
    P[Post from channel] --> S{Already imported?}
    S -->|Yes| SK[Skip]
    S -->|No| T[Title from first 7 words<br/>emoji and formatting stripped]
    T --> C{Title already taken?}
    C -->|Yes| ID[Append message ID]
    C -->|No| K[Create note]
    ID --> K
    K --> M[Metadata:<br/>channel_id, message_id, publish_at]
    M --> ML[Download photos and videos]
    ML --> WL[Post links → wikilinks]
```

**Note title:**
The title comes from the first 7 words of the post. Emoji and markdown formatting are stripped. If another post produces the same title, the message ID is appended to make it unique.

**Metadata written to each note:**
- `telegram_publish_channel_id` — channel ID
- `telegram_publish_message_id` — message ID
- `telegram_publish_message_link` — link to the original post, `https://t.me/c/<channel ID>/<message ID>`
- `telegram_publish_at` — original publish date
- `telegram_import_allow_override: true` — lets a later import overwrite the note, see below

The notes carry `telegram_publish_at` but no `telegram_publish_tags`, so they are not queued for publishing, and each gets an "incomplete telegram publish metadata" note warning. Do not add `telegram_publish_tags` to an imported note unless you mean to post it again: its date is in the past, so it would go out on the scheduler's next run.

**Running the import multiple times:**
- Posts already present in the vault are skipped
- If you delete a note, re-running the import recreates it
- New posts added to the channel since the last import are imported on the next run

### Run an import

The import runs as a [[en/user/telegram-accounts|connected Telegram account]], not a bot. In the admin panel, open **Telegram Accounts** → the account. Its chats and channels are listed; click **Import** on the channel and fill in the form. The same form takes these fields, and the `importTelegramAccountChannel` mutation takes the same input (see [[en/user/telegram-api]]):

| Field | Default | What it does |
|-------|---------|--------------|
| `accountId` | — | The connected account to read the channel with |
| `channelId` | — | The channel's ID as the account's chat list gives it: the `id` from `telegramAccount(id) { dialogs { id title type } }`. It is the bare positive number, not the `-100…` form bots use. The account must have the channel among its chats |
| `basePath` | — | Vault folder for the notes, for example `channel`. A leading `/` is dropped; `..` is refused |
| `withMedia` | `false` | Download photos, videos and files. Off: the embeds are still written into the notes, but the files are not downloaded, so the embeds are broken |
| `skipExists` | `true` | Skip posts that already have a note, matched by channel ID and message ID |

The mutation only queues the import and answers `success: true` at once. The notes appear as the import works through the channel.

### What the import creates

All paths are inside `basePath`:

| Path | What it is |
|------|------------|
| `<title>.md` | One note per post. An album is one note |
| `<title> (<message ID>).md` | A post whose title is already taken by another post |
| `message-<message ID>.md` | A post with no usable text, such as a bare photo |
| `assets/<message ID>_<n>.<ext>` | Media of the post, embedded at the top of its note as `![[./assets/…]]` |
| `assets/tg_ce_<emoji ID>.webp` | A custom emoji, downloaded whatever `withMedia` says |
| `_index.md` | Every post of the channel, oldest first: a `YYYY-MM-DD HH:00` line, then a wikilink to the note. Rewritten on every run |

**Title.** The first non-empty line of the post, without formatting, links, custom emoji, timecodes and leading emoji or punctuation, cut to 7 words. Characters other than letters, digits, spaces, `-`, `_` and `.` are dropped.

**Links between posts.** A link in a post to `t.me/…/<message ID>` of a post in the import becomes `[[title]]`, or `[[title|link text]]` when the link text differs from the title.

**Custom emoji.** Each custom emoji becomes an image, `![alt](./assets/tg_ce_<emoji ID>.webp)`. If the download fails, the image points at `https://ce.trip2g.com/<emoji ID>.webp` instead. How these render is in [[en/user/telegram-emoji]].

**What counts as already imported.** A post is imported if any note in the whole vault has its pair of `telegram_publish_channel_id` and `telegram_publish_message_id`. The folder does not matter: `basePath` is not part of the check. So:

- Moving or renaming the imported notes keeps them imported.
- Importing again into a new `basePath` while the old copy exists imports nothing. To move an archive to a new folder by re-importing, delete the old copy first.

**Overwriting.** With `skipExists: false`, already imported posts are written again into `basePath`. Where a note already sits at the target path, it is replaced only if it still has `telegram_import_allow_override: true`; set it to `false` in a note you have edited to keep it. Where nothing sits at the target path, for example because the old copy is in another folder, a new note is created next to the old one.

**Posts you published from the vault come back as duplicates.** A note published to the channel through `telegram_publish_tags` does not get `telegram_publish_channel_id` or `telegram_publish_message_id` written into it: trip2g keeps that record in its database, not in the note. An import of that channel cannot tell that the post came from a note, so it creates a second note for it under `basePath`. Either import the channel before you start publishing to it from notes, or delete the duplicates after the import. Every imported note has `telegram_publish_message_link`, so a duplicate is the one with that property whose text matches a note you wrote.

### Limitations

- Import requires a connected Telegram account with access to the channel
- Importing a large channel takes time — the process runs in the background

### Related

- [[en/user/telegram|Telegram publishing]] — publish notes from Obsidian to a channel
- [[en/user/telegram-emoji|Custom emoji]] — how custom emoji are stored and rendered
