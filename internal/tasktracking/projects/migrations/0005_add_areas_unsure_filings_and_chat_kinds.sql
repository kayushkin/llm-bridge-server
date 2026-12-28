-- An area is a project that groups others and takes no chats of its own:
-- takes_chats false. No chat is filed under it, and it gives no chat any
-- project context.
ALTER TABLE projects ADD COLUMN takes_chats boolean NOT NULL DEFAULT true;
-- What a chat must be about to be filed here, as the session filer is told
-- it; '' has the filer told the goal instead. The goal says what a project is
-- for, which is often narrower than the chats that belong with it.
ALTER TABLE projects ADD COLUMN chat_scope text NOT NULL DEFAULT '';

-- unsure: the filer filed the chat under its best guess and gave it low odds,
-- so the chat's row offers a move until someone decides.
ALTER TABLE session_filings ADD COLUMN unsure boolean NOT NULL DEFAULT false;
-- The home the model would have picked had project_number been wrong; NULL
-- when no other came close.
ALTER TABLE session_filings ADD COLUMN runner_up_project_number bigint REFERENCES projects (number);
-- What the person wanted done in the chat, one of a fixed list; '' on a
-- filing made before kinds were recorded, and on a chat with no aim.
ALTER TABLE session_filings ADD COLUMN chat_kind text NOT NULL DEFAULT ''
    CHECK (chat_kind IN ('', 'build', 'fix', 'ask', 'find_out', 'operate', 'decide', 'errand', 'create'));
-- How many messages the person had written in the chat when it was judged.
ALTER TABLE session_filings ADD COLUMN person_message_count bigint NOT NULL DEFAULT 0;

-- status gains left_as_filed: someone else had filed the chat, so the filer
-- recorded its own pick and the chat's kind and left the link alone. evidence
-- gains messages and messages_and_brief; name is no longer written.
