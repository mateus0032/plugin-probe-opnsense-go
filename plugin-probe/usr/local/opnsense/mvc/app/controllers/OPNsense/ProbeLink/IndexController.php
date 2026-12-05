<?php

namespace OPNsense\ProbeLink;

class IndexController extends \OPNsense\Base\IndexController
{
    /**
     * Renderiza a página de monitoramento
     */
    public function indexAction()
    {
        $this->view->pick('OPNsense/ProbeLink/index');
    }

    public static function getStatusData()
    {
        return self::getGroupsStatus();
    }

}