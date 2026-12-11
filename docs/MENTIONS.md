# Mentions

When a member starts a message with a mention of the bot, it replies once with:

> Hi, I'm Pen Pen, and I like eating fish!

The greeting is limited to one per 10 minutes for the whole bot, not per
member or per channel. Further mentions while that window is open get a 🐟
reaction on the message instead.

- Only a leading mention counts. Mentioning the bot in the middle of a
  conversation does not trigger the greeting.
- Text after the mention is ignored for now; there are no mention commands.
- The cooldown is held in memory. Restarting the bot resets it, and separate
  instances do not share it.
- The bot needs **Send Messages** to reply and **Add Reactions** to react.
  **Message Content Intent** must also be enabled in the Discord Developer
  Portal.
