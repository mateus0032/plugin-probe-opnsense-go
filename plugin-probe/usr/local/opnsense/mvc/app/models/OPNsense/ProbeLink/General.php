<?php

namespace OPNsense\ProbeLink;

use OPNsense\Base\BaseModel;

/**
 * Model de configuração do ProbeLink (Default Link + Gateway Groups),
 * mapeado 1:1 no schema em General.xml. Toda a configuração (quais
 * grupos são monitorados, com quais alvos/métodos/thresholds) vive aqui,
 * em /conf/config.xml -- ver o comentário extenso em Status.php sobre por
 * que isso foi separado do SQLite (que passa a guardar só telemetria:
 * status/state/history).
 *
 * Sem lógica própria: é o boilerplate padrão de Model do OPNsense (mesmo
 * padrão de toda classe Model do core/plugins), toda leitura/escrita
 * acontece via Status.php usando os métodos herdados de BaseModel
 * (ArrayField::Add()/del()/iterateItems(), serializeToConfig()).
 */
class General extends BaseModel
{
}
