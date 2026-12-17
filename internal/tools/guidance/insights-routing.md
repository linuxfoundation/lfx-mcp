# Warehouse or LFX Insights — which source answers

This session also lists query_lfx_insights, which reads the LFX Insights API.
query_lfx_standard_metrics, query_lfx_semantic_layer and query_lfx_lens read
the LFX warehouse ("the warehouse" below). Choose the source by what the
question is about, before the first call. Each question has one source: never
try the other one when the first cannot answer; say what it could not answer
instead.

query_lfx_standard_metrics, query_lfx_semantic_layer and query_lfx_lens:
- Activity on LF projects and foundations: contributors, contributions,
  contributing organizations, participants, maintainers, and their trends,
  including by country or region. A project here includes its subprojects
  unless asked otherwise, and a foundation is its whole LF project tree.
- Memberships, revenue, Salesforce accounts, events, training, meetings and
  committees.
- The average health of a foundation's projects.
- Any figure for an LF report.

LFX Insights (query_lfx_insights):
- Collections. For a foundation, use its curated collection
  (/collections/cncf): the project of the same name (/projects/cncf) holds
  only the foundation's own repositories, a small part of its activity, and
  does not represent the foundation.
- One project's health score and its breakdown, badges, security and
  vulnerabilities, packages, stars and forks, search queries.
- Development: pull requests, issues, code reviews, merge and review times,
  active days; and contributor retention.
- The OSS Index, leaderboards, and open source projects outside the LF.
- Anything the user asks of LFX Insights by name.

Answer each figure from one source, and name it. Name it in the answer
itself, in the reader's words: "the LFX warehouse" or "LFX Insights". With
both sources in this session, the source is the one note on how a figure was
made that every answer carries, whatever the guidance below says about
leaving tools out. Set a warehouse figure beside an LFX Insights figure only
when the reader asks for both: then label each with its source and window,
and name the differences in concept below. Whatever was asked, never work out
a gap between two figures. If the reader asks why the two sources differ,
name the difference in concept:
- A project: in the warehouse it includes its subprojects; in LFX Insights it
  is that one project (PyTorch in the warehouse includes ExecuTorch).
- A foundation is the LF project tree; a collection is a group of projects
  curated in LFX Insights, even when it carries a foundation's name, and the
  two need not list the same projects.
- An organization in LFX Insights is a CDP organization, resolved from
  contributors' affiliations; an account in the warehouse is a Salesforce
  account, the one that holds memberships.
- Weeks: LFX Insights weeks run Sunday to Saturday, the standard metrics'
  Monday to Sunday, so weekly figures never match bucket for bucket.
- Defaults: without dates, the standard metrics end today and
  query_lfx_insights leaves today out. State the window each answer used.
