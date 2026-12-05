<?php

namespace OPNsense\ProbeLink;

class BackupController extends \OPNsense\Base\IndexController
{
    public function indexAction()
    {
        $this->view->title = "ProbeLink - Backup & Restore";
        $this->view->pick('OPNsense/ProbeLink/backup');
    }
}
