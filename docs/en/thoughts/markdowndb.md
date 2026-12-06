---
title: "MarkdownDB: the same folder, a different road"
description: "MarkdownDB indexes a folder of markdown into SQLite for a site to query. trip2g holds the notes in its own SQLite and serves them itself. Where the two parted, what velite and content-collections do instead, and when each of the four is the better choice."
free: true
lang: en
lang_redirect: "[[ru/thoughts/markdowndb]]"
---

# MarkdownDB: the same folder, a different road

*What this is: a comparison of trip2g with [MarkdownDB](https://github.com/flowershow/markdowndb), which is roughly my old competitor on the engine side. They went a slightly different way. Two more tools get their own sections, [velite](https://github.com/zce/velite) and [content-collections](https://github.com/sdorra/content-collections), because MarkdownDB's README lists them as related efforts. All numbers and dates are as of 2026-12-06. Read this if you are choosing how a folder of markdown becomes data for something else.*

## The same starting point

A folder of markdown already holds data. Frontmatter is a record. A `#tag` in the text is a label. A `[[wikilink]]` is an edge between two documents. A `- [ ] task` is a row in a to-do list. All that is missing is a way to ask questions across the folder: every post with a tag, everything that links to this page, open tasks.

MarkdownDB and trip2g start from exactly this, and both answer it with SQLite. MarkdownDB's about page names it the "Markdown Database Pattern". The two tools parse the same things out of a note: frontmatter, tags in frontmatter and in the body, links in both directions, Obsidian-style wikilinks.

Then they split. MarkdownDB builds the index and hands it to your code. trip2g keeps the index and stays running.

## What MarkdownDB is

A JavaScript library and a CLI. `npx mddb ./blog` walks the folder and writes `markdown.db`, an SQLite file in the current directory, plus a JSON copy in `.markdowndb/files.json`. The tables are `files`, `tags`, `file_tags`, `links` and `tasks`; frontmatter fields become columns of `files`.

You query it two ways. Plain SQL against the file, with any SQLite tool. Or the Node API: `getFiles({ folder, tags, filetypes, frontmatter })`, `getFileByUrl`, `getTags`, and `getLinks({ fileId, direction })` for forward links and backlinks. The frontmatter filter matches exact values only.

The README's example is a Next.js page: `getStaticProps` opens the database and lists the posts that are not drafts. An `npm run mddb` goes into `prebuild`. That is the intended shape: index at build time, read during the build, ship a static site.

The rest:

- **Computed fields.** Functions in `markdowndb.config.js` that get the parsed file and its syntax tree and add fields, such as a title from the first heading.
- **Validation.** The README still marks document types and validation as in progress, but the code has it. `schemas` in the config maps a Zod schema to the first segment of a file's URL path, that is, the top folder. A file that fails stops the whole index with `Validation Failed`.
- **Watch mode.** `--watch` re-reads a changed file, then rewrites every table from the in-memory list of files.
- **Backends.** SQLite by default. MySQL and PostgreSQL through Knex were added on the main branch in March 2026.

The project lives under the Flowershow organisation, formerly `datopian/markdowndb`; its author in `package.json` is Rufus Pollock. 557 stars. The last commit is from 2026-05-21. The npm package `mddb` is still at 0.9.5, published on 2024-03-07, so MySQL, PostgreSQL, `--exec` and the single-file `processMarkdown` API are in the README but not in a release.

## Where we parted

The about page says it directly: MarkdownDB "does one thing: build the index and provide the API. What you do with the data is up to you." It is a deliberate boundary, and a good one for a library. Whoever imports it owns everything after the index: the server, the pages, who may read what.

trip2g took the opposite boundary. It is a running server, one Go binary with one SQLite file, and the notes live in that database. The vault on your disk is how you write them, not where the site reads them from. I described the cost of that in [[en/thoughts/flat-file-cms-revisited]]: trip2g's canonical store is a database, and the files are its surface.

Almost every other difference follows from that one choice.

| | MarkdownDB | trip2g |
|---|---|---|
| Where the index lives | `markdown.db` next to your app | the server's own SQLite |
| When it is built | before your build, or on file change with `--watch` | on every save: sync, git push, an API write |
| How you query it | SQL or a JS API, from your code, with full access | a [[en/user/note-queries\|note query]]: a Jsonnet program stored as a note, run for each visitor with that visitor's access |
| Derived fields | computed fields, JS in the config | [[en/user/frontmatter-patches\|frontmatter patches]], Jsonnet notes in the vault |
| Validation | Zod schema per top folder; one bad file stops the index | [[en/user/validators\|validators]], Jsonnet notes; the note is saved and marked with a warning |
| Writes | you edit the files | [[en/user/two-way-sync\|two-way sync]], [[en/user/git\|git]], `updateNotes` |
| Who reads the result | your site | the website, agents over [[en/user/mcp\|MCP]], a [[en/user/telegram\|Telegram channel]], the GraphQL API |

### A query has to know who is asking

This is where the boundary shows most. In MarkdownDB a query runs inside your build or your server code. There is no reader yet, so the query sees every file, and it is your code's job to decide what reaches a page.

trip2g serves the pages itself, so a query always runs for someone. A note query gets `notes`, already cut down to the notes the visitor may read, and `currentUser`. A guest running the same query as a subscriber gets a shorter list, and the program cannot leak a paid note's title by accident, because that note is not in its input. The price is that the query is Jsonnet, not SQL. You cannot join tables. You filter and group a list of notes with their frontmatter.

### Rules run on save, not on build

MarkdownDB checks a schema when the index is built, and the whole build fails on one bad file. For a static site in CI that is correct: you would rather not deploy.

trip2g has no build to fail. Notes arrive one at a time from Obsidian, from a script, from an agent writing through the API. So a validator marks the note instead of refusing it: the sync CLI lists the message and exits with code 1, `updateNotes` returns it in `warnings`, and the admin panel keeps a list. Frontmatter patches work the same way at load time, so a folder rule applies to a note on the save that brings it in. For the build-time behaviour there is `trip2g lint <folder>`, which runs the same validators on a local folder with no server and fails on a warning too. [[en/thoughts/typed-knowledge-base]] shows a whole ontology built from these three pieces.

### The index is not the end

For MarkdownDB the index is the deliverable. For trip2g it is the middle. The same note is a web page, a search result for an agent connected over MCP, a post in a Telegram channel, and a record an app reads over GraphQL. And because writes come back, a server-side change lands in your vault through two-way sync. That is the [[en/thoughts/contentless-cms|contentless]] idea carried further: the files are yours, and the server is where they are used.

## velite

velite is a build step that turns `content/` into typed data. You define collections in `velite.config.js` with Zod schemas, run `velite`, and get `.velite/posts.json` plus an `index.d.ts` with a type per collection. Your app imports the arrays.

Its strength is the schema helpers. `s.markdown()` and `s.mdx()` compile the body, `s.toc()` and `s.excerpt()` derive from it, `s.slug()` and `s.unique()` check uniqueness across a group, and `s.image()` copies a referenced image into the public folder and returns its size and a blur placeholder. Any field can be transformed on the way.

What it does not do: there are no wikilinks or backlinks, and querying is whatever you do with an array in JavaScript. A schema failure is a logged warning by default; `strict: true` or `--strict` stops the process. Incremental build is still on the roadmap.

826 stars. The latest release on npm is 0.4.0 from 2026-06-17, with 1.0.0-alpha.3 on the `next` tag. The last commit on the main branch is from 2026-08-03. The README lists Chakra UI, Ark UI and Park UI among its users.

## content-collections

content-collections is the same idea, built around framework adapters. A `content-collections.ts` file defines collections with a directory, a glob and a schema in any Standard Schema library: Zod, Valibot or ArkType. Your app imports `allPosts` from a generated module in `.content-collections/generated`, fully typed. There are adapters for Next.js, Vite, Remix, SvelteKit, Qwik, SolidStart and TanStack Start, a CLI for the rest, and the dev server picks up content changes without a restart.

Its `transform` step is where it goes further than velite. A transform is async and can read other collections through `documents(...)`, so you can join posts to authors, or read sibling documents for previous and next links. A document that fails its schema is left out of the collection, and the error is reported. Markdown and MDX compilation are separate packages. The docs include a migration guide from Contentlayer.

1,205 stars, the most of the three. `@content-collections/core` is at 0.15.5, and its packages were released on 2026-12-02.

## Who should use which

**A static Next.js or Astro site whose content lives in the repo.** content-collections or velite, not trip2g and not MarkdownDB. Type safety reaches into your components, a bad document is caught before deploy, and there is no server to run. Pick content-collections if your framework has an adapter or you need joins between collections; pick velite if you want images and markdown handled by the schema itself. Astro also has content collections built in.

**A folder of notes, and you want SQL over it once.** MarkdownDB. `npx mddb ./notes`, open `markdown.db`, write the query. Backlinks, tags from the body and tasks are already in tables. Nothing else here gives you that in one command, and nothing has to keep running afterwards.

**Notes written all the time by several people and agents, read by people with different access, and served to more than a website.** That is the case trip2g was built for. It is also the only one of the four that needs operating: a process to keep up, a database to back up, an admin panel. If you don't need the access rules, the writes or the extra channels, that is overhead you don't have to take on.

Two things trip2g does not have, in fairness. There are no generated TypeScript types: a page's JavaScript gets JSON from a note query and has to trust the validator. And queries are Jsonnet over a list, not SQL over tables, so a question that wants a join is written as a loop.

## What I take from it

MarkdownDB and trip2g read a folder of markdown the same way and keep it in the same database engine. Where they differ is who holds the database afterwards. A library hands it over and stops there, and everything after that is the app's job. A server keeps it, and then has to answer for access, writes and every channel the notes go out to. Neither is the wrong boundary. It depends on whether the thing you are building is a site that reads notes, or a place where notes are kept.
