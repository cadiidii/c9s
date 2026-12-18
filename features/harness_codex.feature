Feature: Codex sessions
  As a c9s user who also uses Codex
  I want to browse and resume my Codex sessions
  So that I can find any session regardless of which agent ran it

  Scenario: A Codex session is summarised from its rollout file
    Given the Codex fixture home directory
    When I scan the Codex context
    Then there is one project "/tmp/alpha" containing one Codex session
    And the Codex session is named "codex-named-thread" with id "codex000-0000-0000-0000-000000000001"
    And the Codex session's last prompt is "codex second"
    And the Codex session has 4 exchanges and 1800 tokens
    And the Codex session has no recorded cost
    And the Codex session is labelled with the harness "codex"

  Scenario: Injected context and damaged lines are not counted as prompts
    Given the Codex fixture home directory
    When I scan the Codex context
    Then the Codex session has exactly 2 user prompts

  Scenario: Codex per-query breakdown shows token deltas and no cost
    Given the Codex fixture home directory
    When I open the per-query breakdown of the Codex session
    Then there are 2 Codex queries with 1000 and 800 tokens
    And every Codex query shows an unknown cost
    And the Codex query models are "model-c"

  Scenario: A project mixing known and unknown cost shows a partial total
    Given a project with one session costing $2.00 and one with no recorded cost
    Then the project cost reads "≥$2.00"
    And a project whose sessions all lack cost reads "—"

  Scenario: Resuming a Codex session launches codex resume in its directory
    Given a fake "codex" program that records how it was launched
    And the Codex fixture home directory
    When I scan the Codex context
    And I resume the Codex session and let it run
    Then codex was launched with "resume" and the session id
    And codex was launched in the directory "/tmp"

  Scenario: Deleting a Codex session warns about Codex's own index
    Given the Codex fixture home directory
    When I scan the Codex context
    Then the delete confirmation for the Codex session mentions Codex's own index

  Scenario: A Codex session without an index entry is named from Codex's thread database
    Given a Codex home with no session index whose thread database titles the fixture session "Fix flaky deploy" on branch "fix/x"
    When I scan the Codex context
    Then the Codex session is named "Fix flaky deploy" with id "codex000-0000-0000-0000-000000000001"
    And the Codex session is on the git branch "fix/x"

  Scenario: A name set in Codex's thread database beats its generated title
    Given a Codex home with no session index whose thread database names the fixture session "Deploy work" and titles it "Fix flaky deploy"
    When I scan the Codex context
    Then the Codex session is named "Deploy work" with id "codex000-0000-0000-0000-000000000001"
