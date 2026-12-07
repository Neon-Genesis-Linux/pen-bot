# Snippets

Snippets are short pieces of reusable text saved to one Discord server.

| Task | Slash command | Bot mention |
|---|---|---|
| Post by name or alias | `/snippet name:<name>` | `@pen-pen s <name>` |
| Browse and filter | `/snippets list` | `@pen-pen s l [prefix] [tag:<tag>]` |
| Preview privately | `/snippets preview` | `@pen-pen s p <name>` |
| Create, edit, or delete | `/snippets create`, `edit`, or `delete` | `@pen-pen s c [name]`, `s e <name>`, or `s d <name>` |
| Lock or unlock | `/snippets lock` or `unlock` | `@pen-pen s lo <name>` or `s u <name>` |
| Manage aliases or tags | `/snippets alias` or `tag` | `@pen-pen s a` or `s t`; add the action and its arguments |

Use `@pen-pen s` for help, or `@pen-pen s show <name>` to post a name that
matches a shortcut. Mention commands that need a private interaction reply
with a button only the requester can use. If a mention gets no reply during
a burst of requests, try again or use the slash command.

In the list, select a snippet to read it and press **Send** to post it in
the current channel. Each snippet can be posted once every 10 seconds, by any
route, including through an alias. Controls expire after 10 minutes and are
tied to the running bot process, so restarting the bot closes them.

Members can change or delete their own unlocked snippets. Guild owners
and members with server-wide Manage Messages or Administrator can manage
any snippet. A lock prevents the author from editing or deleting the
snippet and from changing its aliases or tags, unless the author is staff.
Locking and unlocking also require staff. Everyone can still read and post
locked snippets. Aliases point directly to the original snippet and are
freed when the original is deleted. Tags are reusable across snippets; only
staff can delete a guild-wide tag, which removes it from every snippet that
uses it. Current tags and aliases appear in new posts and previews.

For example, add `quickstart` as an alias for `setup`:

- `/snippets alias add name:setup alias:quickstart`
- `@pen-pen s a add setup quickstart`

To tag the same snippet `guide`, first create the tag, then attach it:

- `/snippets tag create tag:guide` or `@pen-pen s t create guide`
- `/snippets tag attach name:setup tag:guide` or `@pen-pen s t attach setup guide`

## Importing messages

Use **Apps → Save as snippet** on a message, or pass `first_message` and
`last_message` to `/snippets create`. Both endpoints must be in the current
channel or forum post. A range saves text oldest first, up to 1,000 characters
without truncation. The member and bot need permission to view the source and
read its history. Once saved, the text is available server-wide, even if it
came from a restricted channel.

Enable **Message Content Intent** in the Discord Developer Portal before
starting the bot. Mention commands need it too, to read the message that
invokes them. For public snippet posts the bot needs **Embed Links** and
permission to post in the channel or thread.
