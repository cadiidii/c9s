Feature: Session summary cache
  As a c9s user with a lot of session history
  I want warm starts to be fast
  So that opening c9s does not re-read hundreds of megabytes every time

  Scenario: Unchanged files are served from the cache
    Given a copy of the pi fixture sessions and an empty summary cache
    And I scan the copy and save the cache
    And the cached summary's last prompt has been replaced with "from cache"
    When I scan the copy again with the saved cache
    Then the session's last prompt is "from cache"

  Scenario: A changed file is parsed again
    Given a copy of the pi fixture sessions and an empty summary cache
    And I scan the copy and save the cache
    And the cached summary's last prompt has been replaced with "from cache"
    When the session file gets a new prompt "brand new prompt"
    And I scan the copy again with the saved cache
    Then the session's last prompt is "brand new prompt"

  Scenario: A corrupt cache is ignored
    Given a copy of the pi fixture sessions and a corrupt summary cache
    When I scan the copy again with the saved cache
    Then the session's last prompt is "second prompt"

  Scenario: Entries for deleted files are dropped
    Given a copy of the pi fixture sessions and an empty summary cache
    And I scan the copy and save the cache
    When the session file is deleted and the cache is saved again
    Then the cache file no longer mentions the session file
