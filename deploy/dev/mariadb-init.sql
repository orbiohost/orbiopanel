-- Development MariaDB (deploy/compose.dev.yaml). Root logs in only over the
-- socket, as the operating system's root (unix_socket), with no password:
-- the same as a production host, where the agent is the one root client.
ALTER USER 'root'@'localhost' IDENTIFIED VIA unix_socket;
-- No root over TCP: networking is off, and these accounts would only be
-- passwords to guard.
DROP USER IF EXISTS 'root'@'127.0.0.1', 'root'@'::1';
