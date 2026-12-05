<?php
namespace OPNsense\ProbeLink;

class LogprobeController extends \OPNsense\Base\IndexController
{
    public function indexAction()
    {
        $this->view->pick('OPNsense/ProbeLink/logprobe');
    }
}