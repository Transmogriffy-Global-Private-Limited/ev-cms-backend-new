# WI-20261230 Notification centre, slice 1: mail

- Status: Merged to main 2026-12-30 (6057582). Owner: Anubhab (built by a Claude thread). Started 2026-12-30.
- Development-plan reference: notifications.
- Problem: the mail worker sent one mail every 2 seconds, oldest first, so a burst of notification mail would hold back sign-in codes. Mail to customers and Drivers came under our name, and sign-in mail without a link showed a dead "Continue" link.
- Outcome: codes go first and the queue is emptied in one round; one shared layout; one `NOTIFICATION` mail that takes its text from the job; customer and Driver mail carries the CPO's name and invoice logo.
- Claimed surfaces: `src/mail/`, `src/invoice/mail_brand.go`, `main.go` mail wiring, `mail_outbox` (migration `000118`).
- Contract impact: no route or code change (433 operations). `contracts/internal/mail-outbox.md` describes priority, layout and sender.
- Consumers: none need a change.
- Verification: unit and PostgreSQL tests for the order, a failure in the middle, the sender name, the logo and the layout. Not sent through a real mailbox.
- Non-goals: the CPO's own mailbox, notification topics and settings (later slices).
