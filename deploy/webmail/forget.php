<?php

// Deletes what Roundcube keeps (contacts, identities, settings) of mailboxes
// that were deleted, so that whoever gets the address next does not see it.
// The agent runs: php /opt/orbiopanel/forget.php ann@a.test @b.test ...
// "@b.test" means every address of that domain.

$db = new PDO('sqlite:/var/roundcube/db/roundcube.db', null, null, [PDO::ATTR_ERRMODE => PDO::ERRMODE_EXCEPTION]);
$db->exec('PRAGMA busy_timeout = 10000');
$db->exec('PRAGMA foreign_keys = ON');
$one = $db->prepare('DELETE FROM users WHERE username = ?1');
$all = $db->prepare('DELETE FROM users WHERE substr(username, -length(?1)) = ?1');
$n = 0;
$db->beginTransaction();
foreach (array_slice($argv, 1) as $address) {
    $q = $address[0] === '@' ? $all : $one;
    $q->execute([$address]);
    $n += $q->rowCount();
}
$db->commit();
echo $n, "\n";
