pipeline {
  agent any

  options {
    disableConcurrentBuilds()
    timestamps()
    timeout(time: 45, unit: 'MINUTES')
    skipDefaultCheckout(true)
  }

  triggers {
    githubPush()
  }

  stages {
    stage('Checkout main') {
      steps {
        deleteDir()
        checkout scm
        sh '''#!/usr/bin/env bash
          set -Eeuo pipefail
          test "$(git remote get-url origin)" = \
            "https://github.com/ShowSnowBlood/codex2api.git"
          git fetch origin main
          test "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)"
          printf 'SOURCE_COMMIT=%s\n' "$(git rev-parse HEAD)"
        '''
      }
    }

    stage('Build frontend') {
      steps {
        dir('frontend') {
          sh '''#!/usr/bin/env bash
            set -Eeuo pipefail
            npm ci --no-audit --no-fund
            npm run build
          '''
        }
      }
    }

    stage('Run tests') {
      steps {
        sh 'go test ./... -count=1 -timeout 8m'
      }
    }

    stage('Deploy main') {
      steps {
        sh '''#!/usr/bin/env bash
          set -Eeuo pipefail
          COMMIT=$(git rev-parse HEAD)
          sudo -n /usr/local/sbin/deploy-codex2api-main "$COMMIT" \
            | tee deployment-report.txt
        '''
      }
    }

    stage('Verify production') {
      steps {
        sh '''#!/usr/bin/env bash
          set -Eeuo pipefail
          COMMIT=$(git rev-parse HEAD)
          test "$(git -C /opt/codex2api rev-parse HEAD)" = "$COMMIT"
          curl -fsS https://codex2api.dstopology.com/health \
            | tee production-health.json
          grep -q '"status":"ok"' production-health.json
        '''
      }
    }
  }

  post {
    always {
      archiveArtifacts artifacts: 'deployment-report.txt,production-health.json',
        allowEmptyArchive: true,
        fingerprint: true
    }
  }
}
