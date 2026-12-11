require ["fileinto", "mailbox"];
# Rspamd marks mail it finds suspicious (but not bad enough to refuse).
if header :is "X-Spam" "Yes" {
  fileinto :create "Junk";
  stop;
}
