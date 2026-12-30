# WI-20261230 Notification centre

- Status: Merged to main 2026-12-30 (6f5d552, CPO routes f08d597). Owner: Anubhab (built by a Claude thread). Started 2026-12-30.
- Development-plan reference: notifications. Follows `work/archive/WI-20261230-notification-mail.md`.
- Problem: a CPO's office learns of a problem only by opening the analytics page; Drivers have no record of messages; nobody can choose what pops up; a CPO can't write to its customers or send mail from its own address.
- Outcome: topics with CPO rules and personal switches; a Driver inbox; charge finished, charge stopped and low balance messages; messages to all customers or customer groups, now or at a set time; an office bell list with a problem checker, email, browser pop-ups and a daily summary; a CPO's own mailbox with ours as backup.
- Claimed surfaces: `src/notify`, `src/notifysettings`, `src/inbox`, `src/broadcast`, `src/office`, `src/cpomailbox`, `src/webpush`, `src/mail`, the sender of `src/invoice`, office mail of `src/support` and `src/subscriptions`, migrations `000119` to `000123`.
- Contract impact: 7 routes for the customer and Driver apps and 20 CPO routes on the services listed here (460 operations). New permission `customer_news.send`. New dependency `github.com/SherClockHolmes/webpush-go` (MIT).
- Changed behaviour: a customer's ticket or reply used to be mailed to every staff member who may read support; now owners and admins get it by default and others tick the box.
- Consumers: customer app, Driver app, CPO portal (after its routes).
- Verification: unit and PostgreSQL tests of every package above, including a broken mail server, a crash between two batches of a customer message and the decryption of a pop-up. Not done: a real mailbox, a real browser's push service, a real charger.
- Non-goals: phone pop-ups while the app is closed (needs Firebase), repeating customer messages, editable mail text.
