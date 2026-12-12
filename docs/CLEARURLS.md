# ClearURLs

When a member posts a message containing a link with tracking parameters, the
bot replies with an embed of the cleaned links. The original message is left
untouched.

- Only links that changed are listed. Angle brackets keep each link from
  expanding into another embed.
- The bot fetches the ClearURLs catalog when it first needs it, refreshes it
  once a day, and backs off for five minutes after a failed refresh. The
  catalog is cached in memory.
- The bot needs **Message Content Intent**, **View Channel**, **Send
  Messages**, and **Embed Links**. The reply references the original message.
- At most four link messages are handled at once. Extra messages during a
  burst may be skipped rather than queued.
- There is nothing to configure.
