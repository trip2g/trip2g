---
title: Публикация в Telegram через GraphQL API
free: true
lang_redirect: "[[en/user/telegram-api]]"
---

Всё, что админка делает для публикации в Telegram, доступно и как админский вызов GraphQL. Админ или скрипт может завести бота, канал и тестовый канал, подключить аккаунт, импортировать канал и повторить неудачную отправку, не открывая админку. Здесь перечислены вызовы в том порядке, в каком их делать.

Авторизуйтесь как админ на `/_system/graphql`, как описано в [[ru/user/graphql]]. Все вызовы ниже лежат внутри `admin`: `query { admin { … } }` или `mutation { admin { … } }`. Каждая мутация возвращает либо свой результат, либо `ErrorPayload { message }`, поэтому запрашивайте оба:

```graphql
... on ErrorPayload {
  message
}
```

### Канал и тестовый канал через бота

**1. Добавьте бота.** `token` — токен от BotFather.

```graphql
mutation {
  admin {
    createTgBot(input: {
      token: "123456:ABC…"
      description: "Основной бот"
    }) {
      ... on CreateTgBotPayload {
        tgBot { id name }
      }
      ... on ErrorPayload { message }
    }
  }
}
```

**2. Добавьте бота в оба канала в Telegram** администратором с правом «Post messages». Делайте это после шага 1: бота, который уже был в канале, trip2g не увидит, см. [[ru/user/telegram#Канал не появился в админке]].

**3. Получите ID чатов.** `id` здесь — собственный ID чата в trip2g, его и принимают следующие вызовы. Это не ID чата в Telegram.

```graphql
query {
  admin {
    tgBotChats(filter: { botId: 1 }) {
      nodes { id chatTitle chatType }
    }
  }
}
```

**4. Заведите теги.** Теги берутся только из синхронизированных заметок, поэтому отправьте заметку с обоими свойствами, например с датой далеко в будущем. Через API это мутация `pushNotes` — тот же вызов, что делает плагин Obsidian.

```yaml
---
telegram_publish_at: 2099-01-01T00:00:00
telegram_publish_tags:
  - news
---
```

Потом прочитайте ID тегов:

```graphql
query {
  admin {
    allTelegramPublishTags {
      nodes { id label }
    }
  }
}
```

**5. Привяжите теги.** `setTgChatPublishTags` задаёт чату теги для публикации по расписанию, `setTgChatPublishInstantTags` — мгновенные теги. Каждый вызов заменяет весь список чата; пустой `tagIds` его очищает.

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

Теперь синхронизированная заметка с тегом `news` сразу приходит в тестовый канал, а в основной — в момент `telegram_publish_at`.

### Канал через аккаунт

**1. Начните вход.** `apiId` и `apiHash` — данные вашего приложения с my.telegram.org. Telegram пришлёт аккаунту код.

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

**2. Завершите вход** кодом. Если у аккаунта есть облачный пароль, передайте его как `password` в том же вызове. Без него ответом будет ошибка, начинающаяся с `2FA password required`; повторите вызов с паролем.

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

**3. Найдите канал** среди чатов аккаунта. `id` — ID канала в Telegram без префикса `-100`.

```graphql
query {
  admin {
    telegramAccount(id: 1) {
      dialogs { id title type }
    }
  }
}
```

**4. Привяжите теги.** `telegramChatId` — тот самый `id`, строкой. `setTelegramAccountChatPublishInstantTags` принимает те же поля для мгновенных тегов. Оба вызова заменяют весь список.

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

### Импорт канала

Шаги 1–3 из раздела про аккаунт, затем:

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

Вызов только ставит импорт в очередь. Что делает каждое поле и какие заметки появятся — в [[ru/user/Импорт из Telegram]].

### Проверить и повторить отправку

Очередь вместе с отправленными постами. `id` поста — тот ID, который принимают мутации ниже.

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

`status` — одно из `Pending`, `Scheduled`, `Requires attention`, `Outdated`, `Sent`; что они значат — в [[ru/user/telegram#Статус поста]] (в админке они переведены). `post.warnings` — то, из-за чего пост получил Requires attention. `lastError` — отказ Telegram при последней отправке.

Пост с заполненным `lastError` планировщик пропускает, пока какая-нибудь отправка не пройдёт успешно. Устраните причину, затем:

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

Вызов отправляет пост во все каналы, привязанные к его тегам, и пропускает каналы, где пост уже есть. `resetTelegramPublishNote(input: { id: 42 })` удаляет пост из всех каналов, куда он дошёл, и возвращает его в очередь; `lastError` он не очищает. Это способ переотправить пост с новыми медиа, а не повторить неудачную отправку.

### Ещё по теме

- [[ru/user/telegram]] — публикация в Telegram через админку
- [[ru/user/graphql]] — адрес, авторизация, GraphiQL
- [[ru/user/Публикация через аккаунты]] — что аккаунт добавляет к боту
