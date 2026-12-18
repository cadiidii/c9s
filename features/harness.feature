Feature: Harness abstraction and end-to-end test layers
  As a c9s user with sessions from more than one coding agent
  I want c9s to treat each agent as a pluggable harness
  So that Claude Code keeps working unchanged while other agents can be added

  Scenario: A context with no harness is a Claude Code context
    Given a context configured without a harness
    When c9s picks the harness for that context
    Then the harness is "claude"

  Scenario: A context naming an unknown harness is reported clearly
    Given a context configured with the harness "nonesuch"
    When c9s picks the harness for that context
    Then c9s reports that the harness "nonesuch" is unknown

  Scenario: Sessions parsed from Claude Code are labelled with their harness
    Given a real Claude Code session file on disk
    When I scan projects for that context
    Then every session is labelled with the harness "claude"

  Scenario: Resuming a Claude Code session launches claude in the session's directory
    Given a fake "claude" program that records how it was launched
    And a Claude Code session in the directory "/tmp"
    When I resume that session through its harness and let it run
    Then the fake program was launched with the arguments "--resume" and the session id
    And the fake program was launched in the directory "/tmp"
    And the fake program saw the context's isolated config directory

  Scenario: Starting a new Claude Code session launches claude with no arguments
    Given a fake "claude" program that records how it was launched
    When I start a new session in "/tmp" through the harness and let it run
    Then the fake program was launched with no arguments
    And the fake program was launched in the directory "/tmp"

  Scenario: The session list renders as expected in a real running program
    Given a running c9s program on a 100 by 20 terminal showing three fixed sessions
    When I wait for the Session View and quit
    Then the screen matches the saved snapshot "session_list_claude"
