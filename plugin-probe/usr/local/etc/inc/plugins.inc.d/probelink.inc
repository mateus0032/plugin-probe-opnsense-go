<?php

/*
 * Registra o monitor_link (rc.d + actions_probelink.conf, já existentes)
 * como um Serviço nativo do OPNsense. É esta função probelink_services()
 * -- e só ela -- que faz o serviço aparecer no widget "Services" do
 * Dashboard e em Status > Services, com os mesmos controles de
 * start/stop/restart que qualquer serviço nativo (unbound, dpinger...).
 * Não substitui nem duplica o rc.d/configd: só os expõe ao Service
 * Manager central.
 */

function probelink_services()
{
    $services = array();

    $service = array();
    $service['name'] = 'monitor_link';
    $service['description'] = gettext('ProbeLink Gateway Monitor');
    $service['pidfile'] = '/var/run/monitor_link.pid';
    $service['configd']['restart'] = array('probelink restart');
    $service['configd']['start'] = array('probelink start');
    $service['configd']['stop'] = array('probelink stop');
    $services[] = $service;

    return $services;
}
