# Polls

A post can ask the group a question. In the composer, open **Add a poll** and
fill in:

- **Poll question**: up to 160 characters.
- **Choices**: two to ten, one per line, up to 120 characters each. Each
  choice must be different; "Park" and "park" count as the same.
- **Allow more than one answer**: leave it unticked for a single choice, or
  tick it to let people pick any number of answers.
- **Closes (optional)**: a date and time within the next two years, in your
  display time zone. Leave it empty to keep the poll open until you close it.

A poll can't be added to a post later or changed after you share it, so votes
always answer the question as it was asked. You can still edit the post's text.
A post can have just a poll and no text.

## Voting

Every member can vote and change their vote until the poll closes. Changing a
vote replaces the old one in a single step, so it never counts twice. The
person who asked, or an owner, can choose **Close poll now**. A closed poll
keeps its results.

Voting is an ordinary form and works with JavaScript turned off. With
JavaScript on, your vote updates the poll in place, and open pages refresh the
results every 30 seconds until the poll closes.

## Results

Each answer shows its votes, its percentage, a bar, and the names of the
people who chose it. In a single-choice poll the percentages add up to 100. In
a multiple-choice poll each percentage is the share of voters who picked that
answer, so together they can add up to more than 100.

**Votes are not anonymous.** Every member sees who chose what, the same way
they see who wrote each reply. The poll says so above the choices. If a
question needs a secret ballot, ask it somewhere else.

A repost shows the poll's question with a link to vote on the original.

## Who takes part, and your data

- A poll follows its post: every member who can read the timeline sees it,
  including the read-only demo, which shows results without the form.
- Suspended members can't vote, and their votes leave the results while they
  are suspended. Restoring them brings their votes back.
- Removing a post removes its poll, choices, and votes.
- Folkweave has no account deletion. If a member's record is ever deleted from
  the database, their votes go with it.
- Your account archive includes the polls on your own posts, with their
  counts and your own choices but not other members' names, and a
  `poll_votes` list of every poll you voted in, with the question and your
  choices.
- Backups copy the whole database, so they include polls and votes.
- In the [API](api.md), a post with a poll has a `poll` object.
