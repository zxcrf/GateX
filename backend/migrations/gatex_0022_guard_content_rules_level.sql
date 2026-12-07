-- GateX: content-compliance rules carry no enterprise data level.
--
-- The content_* categories (politics / porn / violence / illegal / abuse / ad /
-- other) and prompt_injection were imported at L5 / L4 / L3, as if a slur or a
-- public figure's name were a trade secret. That is wrong twice over.
--
-- The concept is wrong. L1-L7 is the enterprise data classification: it says how
-- damaging it is for THIS company's data to leave the perimeter. A profanity list
-- entry is not company data at all, and neither is a prompt-injection marker. The
-- categories that do carry a level are the data-classification ones — pii,
-- secret, classified, infra, general, and whatever business categories a customer
-- defines — and this file does not touch them.
--
-- The routing side effect is worse. A rule's action can be turned down to warn or
-- shadow, but the event's data_level is copied from the rule, so the event still
-- arrives at L5. Anything at or above L4 is what the policy routes through
-- hard_filter, the internal-only compliance path: an operator who only wanted a
-- warning on a swear word silently moved the request onto the internal network.
--
-- So every content-compliance rule is pinned to data_level = 1 and is handled by
-- its action alone — block, mask, warn, shadow. It takes no part in L1-L7
-- classification and no part in compliance routing.
--
-- Every rule_type is covered, because content compliance is a property of the
-- CATEGORY, not of the rule type. A regex rule that matches a political phrase is
-- content compliance just as much as a keyword rule that matches the same phrase,
-- and it is just as wrong for it to carry an enterprise level. Filtering on
-- rule_type here would also make this file disagree with the write path:
-- normalizeRule pins every content-moderation category to 1 regardless of
-- rule_type, so a regex content rule left at 5 by this migration would be forced
-- to 1 the first time anyone edited it. One category, one answer.
--
-- The other rule types are unaffected in practice. builtin rules are the PII
-- detectors and their categories are the data-classification ones (pii, secret,
-- ...), which the category predicate below does not match. whitelist rules are
-- exemptions whose data_level the engine never reads, so pinning them to 1 is
-- harmless.
--
-- AND data_level <> 1 makes the file idempotent: a re-run matches no row, so it
-- is a no-op, and a row that is already at 1 keeps its updated_at. (The runner
-- records an applied file and does not run it again, so this guard is about a
-- manual re-application, not about every start.)
--
-- updated_at is deliberately NOT written. The rule list is ordered by
-- updated_at DESC, id DESC, so stamping every content rule with one instant
-- would push the whole word list to the top of the page and bury whatever an
-- operator edited by hand last. A migration is not an edit.
--
-- version is deliberately NOT bumped. It is the optimistic lock UpdateRule
-- compares against, so bumping it here would fail every edit that was open in
-- the console while the migration ran. The migration is not an edit.
--
-- Immutable once released; modifies only gatex_guard_rules.
--
-- This is a new file rather than an edit to gatex_0017 because the runner pins
-- every applied migration by SHA-256: editing an applied file refuses to start
-- on each database that already ran it.
--
-- gatex_guard_rules.category is free text (no CHECK), and data_level's CHECK is
-- BETWEEN 1 AND 7, so 1 is a legal value for every row this file writes.

SET LOCAL lock_timeout = '5s';

UPDATE gatex_guard_rules
   SET data_level = 1
 WHERE (category LIKE 'content\_%' ESCAPE '\' OR category = 'prompt_injection')
   AND data_level <> 1;
