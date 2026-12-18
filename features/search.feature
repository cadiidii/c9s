Feature: Searching sessions
  As a c9s user with sessions from several agents
  I want to find a session by name, prompt, project or transcript text
  So that I can sift through everything the way k9s finds a resource by name

  Background:
    Given sessions from every harness
      | harness | id       | name            | project     | branch       | last prompt             |
      | claude  | c-111111 | auth refactor   | /work/api   | feat/login   | add retry to login      |
      | pi      | p-222222 | visualise-ups   | /work/maps  | main         | draw the pipeline map   |
      | codex   | x-333333 | lag investigate | /work/api   | fix/lag      | why is consumer lag up  |

  Scenario Outline: The / filter matches any of name, id, prompt, project, branch and harness
    When I filter the sessions by "<query>"
    Then the listed sessions are "<ids>"

    Examples:
      | query              | ids               |
      | visualise          | p-222222          |
      | AUTH               | c-111111          |
      | x-3333             | x-333333          |
      | pipeline           | p-222222          |
      | /work/api          | c-111111,x-333333 |
      | fix/lag            | x-333333          |
      | codex              | x-333333          |
      | work api           | c-111111,x-333333 |
      | work api lag       | x-333333          |
      | harness:pi         | p-222222          |
      | h:claude login     | c-111111          |
      | harness:pi login   |                   |

  Scenario: Filtering the Projects view finds a project by one of its session names
    When I filter the projects by "lag investigate"
    Then the listed projects are "/work/api"

  Scenario: Full-text search finds sessions by transcript content in every harness
    Given real transcript files for those sessions
    When I run the command ":grep SECOND"
    Then the listed sessions are "p-222222,x-333333"
    And each listed session shows how many lines matched and a snippet around the match

  Scenario: Full-text search is case-insensitive and shows only matching sessions
    Given real transcript files for those sessions
    When I run the command ":grep claude prompt"
    Then the listed sessions are "c-111111"

  Scenario: A full-text search with no matches says so
    Given real transcript files for those sessions
    When I run the command ":grep zebra-not-present"
    Then no sessions are listed
    And the screen says no sessions contain "zebra-not-present"

  Scenario: Escape clears a full-text search
    Given real transcript files for those sessions
    When I run the command ":grep SECOND"
    And I press "esc"
    Then the listed sessions are "c-111111,p-222222,x-333333"

  Scenario: Full-text search can be combined with the / filter
    Given real transcript files for those sessions
    When I run the command ":grep SECOND"
    And I filter the sessions by "harness:codex"
    Then the listed sessions are "x-333333"

  Scenario: Starting a new session in the merged context asks which agent to use
    Given the merged context with a Claude Code, pi and Codex context
    When I press "n" on the first session
    Then c9s asks which harness to start, offering claude, pi and codex
    And pressing "z" keeps asking
    And pressing "esc" cancels the question
    And pressing "p" starts a pi session in that session's directory

  Scenario: Match snippets read as plain text, not raw JSON
    Given real transcript files for those sessions
    When I run the command ":grep SECOND"
    Then the match snippets contain no JSON punctuation

  Scenario Outline: Relative times use the right singular and plural
    Then an age of <minutes> minutes reads "<text>"

    Examples:
      | minutes | text        |
      | 0       | just now    |
      | 1       | 1 min ago   |
      | 5       | 5 mins ago  |
      | 60      | 1 hour ago  |
      | 180     | 3 hours ago |
      | 1440    | 1 day ago   |
      | 4320    | 3 days ago  |
