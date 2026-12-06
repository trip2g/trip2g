---
title: Telegram publishing through the GraphQL API
free: true
lang_redirect: "[[ru/user/telegram-api]]"
---

Everything the admin panel does for Telegram publishing is also an admin GraphQL call. An admin or a script can set up a bot, a channel and a test channel, connect an account, import a channel, and retry a failed post without opening the admin panel. This page lists the calls in the order to make them.

Authenticate as an admin against `/_system/graphql`, as described in [[en/user/graphql]]. Every call below sits under `admin`: `query { admin { … } }` or `mutation { admin { … } }`. Each mutation returns either its payload or an `ErrorPayload { message }`, so ask for both:

```graphql
... on ErrorPayload {
  message
}
```

### A channel and a test channel through a bot

**1. Add the bot.** `token` is the token from BotFather.

```graphql
mutation {
  admin {
    createTgBot(input: {
      token: "123456:ABC…"
      description: "Main bot"
    }) {
      ... on CreateTgBotPayload {
        tgBot { id name }
      }
      ... on ErrorPayload { message }
    }
  }
}
```

**2. Add the bot to both channels in Telegram**, as administrator with "Post messages". Do it after step 1: a bot that was already in a channel is not picked up, see [[en/user/telegram#Connect a Telegram channel]].

**3. Get the chat IDs.** `id` here is trip2g's own ID for the chat, the one the next calls take. It is not Telegram's chat ID.

```graphql
query {
  admin {
    tgBotChats(filter: { botId: 1 }) {
      nodes { id chatTitle chatType }
    }
  }
}
```

**4. Create the tags.** Tags come only from synced notes, so push a note that carries both properties, for example with a date far in the future. Through the API that is the `pushNotes` mutation, the same call the Obsidian plugin makes.

```yaml
---
telegram_publish_at: 2099-01-01T00:00:00
telegram_publish_tags:
  - news
---
```

Then read the tag IDs:

```graphql
query {
  admin {
    allTelegramPublishTags {
      nodes { id label }
    }
  }
}
```

**5. Map the tags.** `setTgChatPublishTags` sets the scheduled tags of a chat, `setTgChatPublishInstantTags` its Instant Tags. Each call replaces the chat's whole list; an empty `tagIds` clears it.

```graphql
mutation {
  admin {
    main: setTgChatPublishTags(input: {
      chatId: 10
      tagIds: [3]
    }) {
      ... on SetTgChatPublishTagsPayload { success }
      ... on ErrorPayload { message }
    }
    test: setTgChatPublishInstantTags(input: {
      chatId: 11
      tagIds: [3]
    }) {
      ... on SetTgChatPublishInstantTagsPayload { success }
      ... on ErrorPayload { message }
    }
  }
}
```

From now on a synced note tagged `news` arrives in the test channel at once, and in the main channel at its `telegram_publish_at`.

### A channel through an account

**1. Start the sign-in.** `apiId` and `apiHash` are your application's credentials from my.telegram.org. Telegram sends a code to the account.

```graphql
mutation {
  admin {
    startTelegramAccountAuth(input: {
      phone: "+10000000000"
      apiId: 12345
      apiHash: "…"
    }) {
      ... on AdminStartTelegramAccountAuthPayload {
        authState { state }
      }
      ... on ErrorPayload { message }
    }
  }
}
```

**2. Finish it** with the code. If the account has a cloud password, pass it as `password` in the same call. Without it the answer is an error starting with `2FA password required`; call again with the password.

```graphql
mutation {
  admin {
    completeTelegramAccountAuth(input: {
      phone: "+10000000000"
      code: "12345"
    }) {
      ... on AdminCompleteTelegramAccountAuthPayload {
        account { id isPremium }
      }
      ... on ErrorPayload { message }
    }
  }
}
```

**3. Find the channel** among the account's chats. `id` is the channel's Telegram ID without the `-100` prefix.

```graphql
query {
  admin {
    telegramAccount(id: 1) {
      dialogs { id title type }
    }
  }
}
```

**4. Map the tags.** `telegramChatId` is that `id`, as a string. `setTelegramAccountChatPublishInstantTags` takes the same input for Instant Tags. Both replace the whole list.

```graphql
mutation {
  admin {
    setTelegramAccountChatPublishTags(input: {
      accountId: 1
      telegramChatId: "1234567890"
      tagIds: [3]
    }) {
      ... on AdminSetTelegramAccountChatPublishTagsPayload {
        success
      }
      ... on ErrorPayload { message }
    }
  }
}
```

### Import a channel

Steps 1–3 of the account section, then:

```graphql
mutation {
  admin {
    importTelegramAccountChannel(input: {
      accountId: 1
      channelId: 1234567890
      basePath: "channel"
      withMedia: true
    }) {
      ... on AdminImportTelegramAccountChannelPayload {
        success
      }
      ... on ErrorPayload { message }
    }
  }
}
```

The call only queues the import. What each field does and which notes appear is in [[en/user/telegram-import]].

### Check and retry posts

The queue, with sent posts included. `id` of a post is the ID the mutations below take.

```graphql
query {
  admin {
    allTelegramPublishNotes(filter: { includeSent: true }) {
      nodes {
        id
        status
        publishAt
        lastError
        post { warnings }
      }
    }
  }
}
```

`status` is one of `Pending`, `Scheduled`, `Requires attention`, `Outdated`, `Sent`; what each means is in [[en/user/telegram#Check post status]]. `post.warnings` lists what made a post Requires attention. `lastError` is Telegram's refusal of the last send.

A post with `lastError` set is skipped by the scheduler until a send succeeds. Fix the cause, then:

```graphql
mutation {
  admin {
    sendTelegramPublishNoteNow(input: { id: 42 }) {
      ... on SendTelegramPublishNoteNowPayload {
        publishNote { id }
      }
      ... on ErrorPayload { message }
    }
  }
}
```

It sends to every channel the post's tags map to and skips channels that already have it. `resetTelegramPublishNote(input: { id: 42 })` deletes the post from every channel it reached and puts it back in the queue; it does not clear `lastError`. Use it to re-send a post with new media, not to retry a failure.

### Related

- [[en/user/telegram]] — the same setup in the admin panel
- [[en/user/graphql]] — endpoint, authentication, GraphiQL
- [[en/user/telegram-accounts]] — what an account adds over a bot
