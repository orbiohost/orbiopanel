<?php

// Roundcube for the panel's mail server. Settings that differ between servers
// come from the environment: WEBMAIL_HOST (the mail host name), WEBMAIL_KEY
// (32 characters or more) and, in development, WEBMAIL_CA.

$host = getenv('WEBMAIL_HOST');
$ssl = [
    'verify_peer' => true,
    'verify_peer_name' => true,
    'peer_name' => $host,
];
if (getenv('WEBMAIL_CA')) {
    $ssl['cafile'] = getenv('WEBMAIL_CA');
}

$config = [];
$config['db_dsnw'] = 'sqlite:////var/roundcube/db/roundcube.db?mode=0600';
$config['temp_dir'] = '/tmp';
$config['log_driver'] = 'stdout';
$config['log_logins'] = true;

// Only this server's mailboxes, over TLS, signed in as oneself. Postfix
// checks that the sender address belongs to the mailbox.
$config['imap_host'] = "ssl://{$host}:993";
$config['imap_conn_options'] = ['ssl' => $ssl];
$config['smtp_host'] = "ssl://{$host}:465";
$config['smtp_conn_options'] = ['ssl' => $ssl];
$config['smtp_user'] = '%u';
$config['smtp_pass'] = '%p';
$config['max_message_size'] = '50M';

// The mailbox password is kept, encrypted, in the session only.
$config['cipher_method'] = 'AES-256-CBC';
$config['des_key'] = substr(hash('sha256', getenv('WEBMAIL_KEY')), 0, 32);
$config['session_samesite'] = 'Lax';
$config['login_username_filter'] = 'email';
$config['login_rate_limit'] = 5;

// Caddy, as seen from this container: the gateway of the webmail network.
// Its X-Forwarded-For and -Proto are believed, nobody else's.
$config['proxy_whitelist'] = ['10.213.7.1'];

$config['product_name'] = 'Webmail';
$config['skin'] = 'elastic';
// Spelling is checked by the browser; nothing is sent to other services.
$config['enable_spellcheck'] = false;
$config['plugins'] = ['archive', 'zipdownload', 'orbiopanel'];
$config['archive_mbox'] = 'Archive';
$config['show_images'] = 0;
