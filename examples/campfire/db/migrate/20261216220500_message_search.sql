CREATE VIRTUAL TABLE message_search_index USING fts5(body, tokenize=porter);

CREATE TRIGGER forget_message AFTER DELETE ON messages
BEGIN
    DELETE FROM message_search_index WHERE rowid = OLD.id;
END;

CREATE TRIGGER rename_indexed_file AFTER UPDATE OF filename ON message_files
WHEN (SELECT body FROM messages WHERE id = NEW.message_id) = ''
BEGIN
    UPDATE message_search_index SET body = NEW.filename WHERE rowid = NEW.message_id;
END;

---- create above / drop below ----

DROP TRIGGER rename_indexed_file;
DROP TRIGGER forget_message;
DROP TABLE message_search_index;
