# Mentions

When a member starts a message with a mention of the bot, it replies once with:

> Hi, I'm Pen Pen, and I like eating fish!

The greeting is limited to one per 10 minutes for the whole bot, not per
member or per channel. Further mentions while that window is open get a 🐟
reaction on the message instead.

- This works in server channels and threads, not in direct messages.
- Only a leading mention counts. Mentioning the bot in the middle of a
  conversation triggers neither the greeting nor the reaction.
- Messages from bots and webhooks are ignored.
- There are no mention commands yet, so text after the mention does not change
  the greeting. When a mention command is added, it registers its first word
  and takes precedence over both the greeting and the cooldown reaction.
- The 10-minute window starts when the bot decides to greet, even if sending
  the reply fails. A reaction does not extend it.
- At most four mentions are handled at once. Extra mentions during a burst
  may be skipped rather than queued.
- The cooldown is held in memory. Restarting the bot resets it, and separate
  instances do not share it.
- The bot needs **View Channel**, **Send Messages** (or **Send Messages in
  Threads**), and **Add Reactions**. It requests the non-privileged **Guild
  Messages** intent to receive message events. Mention replies do not need
  **Message Content Intent**: Discord includes content for messages that
  mention the bot. The {doc}`/CLEARURLS` page covers link cleaning, which
  still needs that intent.
