<?php

namespace OPNsense\ProbeLink\Api;

use OPNsense\Base\ApiControllerBase;
use OPNsense\ProbeLink\Status;

class BackupController extends ApiControllerBase
{
    /**
     * GET export - Returns the JSON configuration
     */
    public function exportAction()
    {
        $data = Status::exportConfig();
        
        $this->response->setHeader("Content-Type", "application/json");
        $this->response->setHeader("Content-Disposition", "attachment; filename=probelink_backup_" . date('Ymd_His') . ".json");
        
        return $data;
    }

    /**
     * POST import - Receives JSON configuration, validates and restores it
     */
    public function importAction()
    {
        if ($this->request->isPost() && !empty($_FILES['backupFile']['tmp_name'])) {
            $tmpName = $_FILES['backupFile']['tmp_name'];
            $extension = pathinfo($_FILES['backupFile']['name'], PATHINFO_EXTENSION);
            
            if (strtolower($extension) == 'json') {
                $content = file_get_contents($tmpName);
                $data = json_decode($content, true);
                
                if ($data === null) {
                    return ['status' => 'error', 'message' => 'Arquivo JSON inválido.'];
                }

                if (!isset($data['version'])) {
                    return ['status' => 'error', 'message' => 'O arquivo não é um backup válido do ProbeLink.'];
                }

                $result = Status::validateAndImportConfig($data);

                if ($result['success']) {
                    return ['status' => 'ok', 'message' => 'Configurações importadas com sucesso!'];
                } else {
                    if (isset($result['divergences'])) {
                        return [
                            'status' => 'divergences',
                            'message' => 'Ocorreram divergências com os dados do OPNsense. A importação foi bloqueada.',
                            'divergences' => $result['divergences']
                        ];
                    }
                    return ['status' => 'error', 'message' => 'Erro ao importar: ' . ($result['error'] ?? 'Erro desconhecido')];
                }
            } else {
                return ['status' => 'error', 'message' => 'Apenas arquivos .json são permitidos.'];
            }
        }
        return ['status' => 'error', 'message' => 'Nenhum arquivo enviado ou formato inválido. Use um arquivo .json.'];
    }
}
