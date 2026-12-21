-- A second request must not repeat a card creation whose outcome is unknown.
CREATE UNIQUE INDEX agent_ticket_opening ON revisions (note) WHERE action = 'agent_opening';
