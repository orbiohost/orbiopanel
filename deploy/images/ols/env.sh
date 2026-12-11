# Shared start-up for the panel's terminal and cron jobs (PLAN P1-D10,
# P1-D11). The terminal's shellrc sources it; cron jobs get it through
# BASH_ENV, so every bash they start has it too.
#
# php and wp use the newest PHP in the image. A site's own version is at
# /usr/local/lsws/lsphpXY/bin/php.
for _v in 86 85 84 83; do
  if [ -x "/usr/local/lsws/lsphp$_v/bin/php" ]; then
    _orbio_php="/usr/local/lsws/lsphp$_v/bin/php"
    break
  fi
done
unset _v
if [ -n "${_orbio_php:-}" ]; then
  php() { "$_orbio_php" "$@"; }
  wp() { "$_orbio_php" -d memory_limit=256M /usr/local/lib/orbio/wp-cli.phar "$@"; }
fi
export WP_CLI_DISABLE_AUTO_CHECK_UPDATE=1 PAGER=cat
