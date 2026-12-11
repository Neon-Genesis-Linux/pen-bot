# ClearURLs

When a member posts a message containing a link with tracking parameters, the
bot replies with an embed of the cleaned links. The original message is left
untouched.

- Only links that changed are listed once, in the order they first appear.
  Angle brackets keep each link from expanding into another embed. If the
  list reaches Discord's embed limit, it stops and a trailing `…` marks the
  cut.
- The bot fetches the ClearURLs catalog from `rules2.clearurls.xyz` when it
  first needs it, refreshes it once a day, and backs off for five minutes after
  a failed refresh. There is no bundled offline catalog: if the catalog cannot
  be fetched and nothing is cached, the bot sends no cleaned-link reply.
- A reply references the original message. If that message is deleted before
  the reply is sent, the bot sends nothing rather than a detached embed.
- The bot needs **Message Content Intent**, **View Channel**, **Send
  Messages** (or **Send Messages in Threads**), and **Embed Links**.
- At most four link messages are handled at once. Extra messages during a
  burst may be skipped rather than queued.
- There are no bot settings to configure.
