# Building a client for Reverb

This guide is for anyone writing a native app for Reverb. The API itself is
described in [`internal/api/openapi.yaml`](../internal/api/openapi.yaml), which
every server also serves at `/api/v1/openapi.yaml`. It is OpenAPI 3.0.3, tests
keep it in step with the handlers, and you can generate a client from it. This
page covers what a specification can't: which calls belong together, and in what
order.

All paths below are under `/api/v1`. Errors are JSON, `{ "error": "..." }`.
Ignore fields, event types and list values you don't know; new ones can appear.

## Find the server

There is no discovery on the network: ask the user for the address, for example
`https://music.example.com`. Then, without a session:

1. `GET /health` answers `{"status":"ok"}` when the server is up.
2. `GET /version` gives its version (`dev` for a build without one).
3. `GET /setup/status`: when `setupRequired` is true there is no account yet.
   `POST /setup/admin` creates the owner and signs them in.
4. `GET /auth/registration-status` says whether to offer `POST /auth/signup`,
   and whether an invite code works.

## Sign in

Send a `device` with the login. Without it you get a browser cookie instead of a
token.

```http
POST /api/v1/auth/login
{"username":"ann","password":"...","device":{"name":"Ann's iPhone","kind":"phone"}}

{"ok":true,"id":"...","token":"...","expiresAt":1790000000}
```

`/setup/admin` and `/auth/signup` take the same `device`. Keep the token in the
keychain, because it is shown only once, and send it with every request:

```http
Authorization: Bearer <token>
```

- **Renewal is automatic.** A session lasts 30 days from when it was last used.
  Using it moves the end forward, at most once a day, and the token stays the
  same. There is no refresh call. An open socket alone does not count as use.
- **401 means sign in again.** The session ran out, or was ended from another
  device, or the password was reset, or the account was disabled or deleted.
  Keep unsent plays until the user is back.
- `GET /account/sessions` lists the user's sessions, `DELETE
  /account/sessions/{id}` ends one, and `POST /auth/logout` ends this one.
- Sign-in, sign-up and setup share a limit of 10 tries a minute for each address.
  After that comes a 429 with `Retry-After`.
- Leave cookies out. A request that changes something, carries the session cookie
  and names another host in `Origin` is refused.

`GET /me` says who is signed in and what their role allows. Hide what they can't
do: each operation lists what it needs in `x-required-capabilities`. Check each
capability by name. `is_admin` does not stand for the others.

## Play music

`GET /stream/{id}` sends a song and `GET /cover/{id}` a cover. Both take a library
id or a `canonicalId`. Streams support `Range`.

`quality` picks what is sent:

| `quality` | Sent |
| --- | --- |
| `original`, or left out | the file as it is |
| `high` | AAC at about 256 kbit/s |
| `normal` | AAC at about 160 kbit/s |
| `low` | AAC at about 96 kbit/s |

The server makes the AAC copy (M4A) the first time it is asked for, and keeps it
for a while. That first request waits until the copy is ready, for up to 25
seconds, so allow for a slow start. A `HEAD` request for the next song prepares
its copy. The original is sent when it is already small enough, or when no copy
could be made. The `X-Reverb-Quality` header says which quality you got.

### Signed links

AVPlayer, AirPlay and background downloads can't always send a header. For those,
ask for links that carry their own permission:

```http
POST /api/v1/media/sign
{"items":[{"kind":"stream","id":"t1","quality":"high"},{"kind":"cover","id":"c1","size":600}]}

{"expiresAt":1790000000,"items":[{"kind":"stream","id":"t1","quality":"high","url":"/api/v1/stream/t1?..."}, ...]}
```

- 1 to 100 items at a time. The answer keeps their order.
- `url` starts at the server's root. Put the address of the server before it, and
  change nothing else: any change breaks the link.
- A link works for 6 hours, for that one stream or cover only. Sign again when it
  answers 401.
- Ids are not checked, so a link to a song that doesn't exist answers 404.
- Anyone who has the link can use it. Keep links out of logs. Signing out does not
  end them; disabling or deleting the account does.

## Keep a copy of the library

`GET /library/changes` is a feed of songs added, changed and removed.

```
cursor = saved cursor, or nothing for a full sync
repeat:
  page = GET /library/changes?limit=500&since=<cursor>
  in one transaction:
    if page.reset: delete every local song
    store page.tracks by id, replacing what is there
    delete the ids in page.deleted
    save page.cursor
  cursor = page.cursor
until page.hasMore is false
```

- **`reset`** comes when the server can't continue from your cursor: the app was
  away for more than about 90 days, the server moved to another library, or its
  database was restored. The page that says so is also the first page of the new
  copy, so clear first and then store it.
- Apply a page and save its cursor together. After a crash you then just go on.
- `limit` counts songs and deletions together: 500 when left out, 1000 at most.
- 503 with `Retry-After` means the library is still being indexed for the first
  time. Keep what you have and try later.
- 400 means the cursor is damaged. Start over without `since`.
- Sync when the app opens, after the socket reconnects, and when `library.indexed`
  arrives.

Albums and artists have no feed. Build them from `albumId`, `albumArtist`,
`artistId` and the like on each song.

## Keep the likes

`GET /likes?since=` works the same way, over liked songs, albums and artists
together. Send `since` empty to start. Store `added` by `kind` and `key`, drop the
pairs in `removed`, and treat `cursor`, `hasMore`, `reset` and 503 as above. A 400
also comes when `since` is combined with `kind` or `cursor`.

- `PUT /likes` likes something and returns it with its `key`. `DELETE
  /likes/{kind}/{key}` takes it back. Escape the key in the path. Both can be
  repeated safely.
- A like can come again in `added` when its song enters or leaves the library.
- `POST /likes/lookup` tells for up to 500 items whether they are liked. Use it
  for search results.
- `likes.changed` arrives on all the user's devices, also the one that made the
  change. It lists the changes, or sets `resync`, and then you should fetch the
  feed.

## Report plays, also from offline

There are two reports. Send both, each from its own queue:

- **Plays** feed the statistics and Last.fm. Report one when the song was heard
  for half its length or for four minutes, whichever comes first. That is what
  the web app does; the server doesn't check it.
- **Listens** teach the recommendations. Report every song when it ends, with an
  `outcome`: `completed`, `skip_early`, `skip_late` or `stopped`.

Write each to disk first, with a new `clientId` (a UUID fits) and the time it
started. Then send the queue with `POST /plays/batch` and `POST /listens/batch`:

```http
POST /api/v1/plays/batch
{"userId":"...","items":[{"clientId":"6f1c...","libraryTrackId":"t1","title":"Halo","artist":"Beyoncé",
  "album":"I Am... Sasha Fierce","durationMs":261000,"msPlayed":261000,"completed":true,"playedAt":1790000000}]}
```

- 1 to 100 items and at most 1 MB in one request.
- Send `userId`, the id of the account the queue belongs to. If someone else is
  signed in by then, the server answers 401 and stores nothing. Keep the items.
- The answer has one result for each item. Delete `recorded` and `duplicate`, and
  `rejected` too, as those can never be stored. Send `error` again later.
- Repeating a request is safe because of `clientId`. For a play, a repeat also
  raises `msPlayed` and `completed`, so you can send a play when it qualifies and
  again when it ends.
- Times are unix seconds. A time before 2020 or more than 24 hours ahead is
  rejected.
- Plays from more than two weeks ago count in the statistics but don't go to
  Last.fm, which ignores them.

`POST /scrobble/nowplaying` shows the current song on Last.fm. It never fails
because of Last.fm, so don't queue it.

## The event socket

Open a WebSocket on `/ws` with the same `Authorization` header. Every message,
both ways, is a JSON text frame: `{"type":"...","payload":{...}}`. The operation
`connectEvents` in the specification lists each type with the schema of its
payload, under `x-websocket-messages`. The ones most apps need:

| Type | What to do |
| --- | --- |
| `library.indexed` | Get the library changes |
| `likes.changed` | Apply the changes, or get the feed |
| `playlist.changed` | Fetch that playlist (404 when access is gone), and the list |
| `notification` | Show it |
| `download.*` | Update the download list |

The server keeps no events for clients that are away. After every connect, run
the library and likes sync and refresh what is on screen.

**Closing.** Code 1008 means the session ended: go to the sign-in screen and don't
try again with that token. After anything else, wait a little and connect again,
longer each time. Changes to the user's role apply without a new connection.

## Play on several devices

One account has one playback session, much like Spotify Connect. At most one
device is active: it plays the audio, owns the queue and reports its state. All
others are remote controls.

**Join.** Send `playback.hello` once after every connect:

```json
{"type":"playback.hello","payload":{"id":"<kept across restarts>","name":"Ann's iPhone","kind":"phone","features":["queueBatch"]}}
```

`kind` is `web`, `desktop`, `phone` or `discord`. A second connection with the same
`id` replaces the first, so give each install its own. A device never starts as
the active one, not even after a short break in the connection. If it was playing
and still is, it claims the session again.

**Everyone gets `playback.session`** on any change: the devices, `activeDeviceId`,
the `state` and `serverTime`. While `state.playing` is true, the position now is
`positionMs + (serverTime - updatedAt) + time since the frame arrived`.

**The active device**

- sends `playback.claim` with its full state when the user presses play on it;
- sends `playback.state` when the song, queue, position (a seek), volume or play
  state changes. The server moves the position on by itself in between;
- carries out each `playback.command`, then sends its new state;
- stops at once on `playback.deactivate`.

State from a device that isn't active is dropped.

**A remote control**

- sends `playback.command` with an `action` such as `toggle`, `next`, `seek` or
  `playTracks`, and shows the result when `playback.session` comes back;
- sends `playback.transfer` with a `deviceId` to move the music, to itself if it
  likes. The old device gets `playback.deactivate` and the new one
  `playback.activate`, with the state to go on from. `play` says whether it should
  start at once.

When the active device disconnects, the session stays, paused, with no active
device. Commands then go nowhere, so claim or transfer instead.

**Long queues.** A state holds at most 1000 songs. Send a window around the current
song and set `queueOffset` to how many songs come before it. Commands count their
positions from the `base` they carry, which is the `queueOffset` of the state the
sender saw. Send `enqueueNext`, and `enqueue` with several `tracks`, only to devices
that list `queueBatch`. Send the others `enqueue` with one `track` at a time.

## Known limits

- Invalid playback frames are ignored without an answer. So is a hello when 20
  devices are already there.
- A frame over 1 MiB, or one that isn't JSON, ends the connection. So does not
  reading for 10 seconds.
- There are no push notifications through Apple or Google. Events reach an app
  only while its socket is open.
- Playlists have no change feed. Fetch them again on `playlist.changed` and after
  a reconnect.
- There is no download route for offline use. Save what `/stream` sends.
- Search in online sources and the coverage of an artist's albums are Server-Sent
  Events, not JSON. The schema of each event is in `x-sse-data`.
- `GET /likes` returns one of two shapes, depending on whether `since` was sent.
- Statistics and `POST /plays` use PascalCase fields. The batch routes use
  camelCase.
