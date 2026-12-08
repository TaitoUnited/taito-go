-- used by: create

SELECT format('CREATE ROLE %I', :'dbuserviewer')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'dbuserviewer')
\gexec
ALTER ROLE :"dbuserviewer" WITH LOGIN PASSWORD :'passwordviewer'
  NOSUPERUSER NOCREATEDB NOCREATEROLE CONNECTION LIMIT 20;
ALTER ROLE :"dbuserviewer" SET statement_timeout = '60s';
