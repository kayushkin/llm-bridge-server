-- The latest reading of each machine's repositories folder: every git work
-- tree directly inside it, with its branch, commits not pushed and files not
-- committed. One row per machine, replaced by each report; a runner's is
-- filed under the machine its token belongs to. report_json is
-- msg.RepositoryCopiesReport whole.
CREATE TABLE machine_repository_copies (
    machine_id  text COLLATE "C" PRIMARY KEY,
    read_at     timestamptz NOT NULL,
    report_json text NOT NULL
);
