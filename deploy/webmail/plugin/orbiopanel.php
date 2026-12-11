<?php

/**
 * Tells Dovecot the visitor's own address, so that it slows down the visitor
 * who guesses passwords and not everybody who uses the webmail. Dovecot
 * believes it only from the webmail network (login_trusted_networks).
 */
class orbiopanel extends rcube_plugin
{
    #[Override]
    public function init()
    {
        $this->add_hook('storage_connect', [$this, 'connect']);
    }

    public function connect($args)
    {
        $args['preauth_ident'] = ['x-originating-ip' => rcube_utils::remote_addr()];

        return $args;
    }
}
