Feature: pi sessions
  As a c9s user who also uses pi
  I want to browse and resume my pi sessions next to my Claude Code ones
  So that I can find any session regardless of which agent ran it

  Scenario: A pi session is summarised from its file
    Given the pi fixture sessions directory
    When I scan the pi context
    Then there is one project "/tmp/alpha" containing one pi session
    And that session is named "visualise-ups-meg" with id "pi-aaaa"
    And that session's last prompt is "second prompt"
    And that session has 4 exchanges, 350 tokens and a cost of $0.035
    And that session is labelled with the harness "pi"

  Scenario: Damaged lines in a pi file are skipped
    Given the pi fixture sessions directory
    When I scan the pi context
    Then the pi session was still parsed in full

  Scenario: pi per-query breakdown uses pi's own cost
    Given the pi fixture sessions directory
    When I open the per-query breakdown of the pi session
    Then there are 2 queries
    And the query costs add up to $0.035
    And the first query's prompt is "first prompt"

  Scenario: Resuming a pi session launches pi in its directory
    Given a fake "pi" program that records how it was launched
    And the pi fixture sessions directory
    When I scan the pi context
    And I resume the pi session and let it run
    Then pi was launched with "--session" and the session's file
    And pi was launched in the directory "/tmp"

  Scenario: The merged context shows pi and Claude sessions for the same directory together
    Given contexts for Claude Code and pi fixtures
    When I scan every context together
    Then there is one project "/tmp/alpha" with sessions from the harnesses "claude, pi"
    And the screen for that merged view matches the saved snapshot "all_context"

  Scenario: The merged context only exists when more than one harness is configured
    Given contexts for two Claude Code profiles
    Then the context list does not include "all"
    Given contexts for Claude Code and pi fixtures
    Then the context list starts with "all"

  Scenario: Resume in the merged context uses the session's own harness
    Given a fake "pi" program that records how it was launched
    And contexts for Claude Code and pi fixtures
    When I scan every context together
    And I resume the pi session from the merged view
    Then pi was launched with "--session" and the session's file

  Scenario: The h key cycles a harness filter through the merged view
    Given contexts for Claude Code and pi fixtures
    And I scan every context together
    And the merged Session View is open
    When I press h
    Then only claude sessions are listed
    When I press h
    Then only pi sessions are listed
    When I press h
    Then sessions from every harness are listed again

  Scenario: The h key does nothing when only one harness is configured
    Given contexts for two Claude Code profiles
    And the merged Session View is open
    When I press h
    Then sessions from every harness are listed again

  Scenario: Labels are keyed per harness so IDs from different agents never collide
    Given a Claude Code session and a pi session that share the id "same-id"
    When I label the pi session "pi label"
    Then the pi session shows "pi label" and the Claude Code session does not
    And a label stored under the bare id "same-id" still applies to the Claude Code session

  Scenario: The header marks spend as partial when a harness records no cost
    Given a session active this month whose harness records no cost
    Then the header spend reads "$0.00 + n/a"
