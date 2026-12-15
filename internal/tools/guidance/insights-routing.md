# Warehouse or LFX Insights — which source answers

This session also lists query_lfx_insights and explore_lfx_insights. They read
the LFX Insights API: open source projects and collections as LFX Insights
shows them. The standard metrics, the semantic layer and query_lfx_lens read
the LFX warehouse. Choose the source before the first call:

- Staff and internal questions: the warehouse tools, first. Memberships,
  revenue, Salesforce accounts, foundations and the LF project hierarchy,
  events, training, meetings, marketing, and any figure for an LF report.
- Insights questions: the Insights tools. Collections, Insights metrics such
  as the health score, badges, the OSS Index, and a project as LFX Insights
  shows it.
- Fallback: when no warehouse tool covers the question, try the Insights
  tools, and say the figure came from LFX Insights.

Answer each figure from one source. Never set a warehouse figure beside an
LFX Insights figure for the same question, and never explain a gap between
them: name the source and the concept the figure used, and offer the other
source's reading only if the reader asks for it.

The two sources keep different concepts on purpose; say which one an answer
used:

- A collection is a group of projects curated in LFX Insights. It is not a
  foundation, even when it carries a foundation's name: a foundation's
  projects are the LF project hierarchy, which only the warehouse tools read.
- An organization in LFX Insights is a CDP organization, resolved from
  contributors' affiliations. An account in the warehouse is a Salesforce
  account, the one that holds memberships. Never present one as the other.

Reading LFX Insights figures:

- Days are whole UTC days, and weekly buckets run Sunday to Saturday.
  State the window as query_lfx_insights echoes it.
- When a project joins a collection, its history reaches the collection's
  figures only after a manual backfill, so a recently added project can be
  missing or undercounted. Say so when a collection figure is the answer.
