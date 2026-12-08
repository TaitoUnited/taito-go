-- used by: delete

-- Terminate connections to :database
SELECT pg_terminate_backend( pid ) FROM pg_stat_activity
WHERE pid <> pg_backend_pid( ) AND datname = :'database';

DROP DATABASE IF EXISTS :"database";

DROP DATABASE IF EXISTS :"databaseold";
