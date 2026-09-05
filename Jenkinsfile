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
    // Polling is a transport fallback while the external GitHub webhook is being moved.
    pollSCM('H/5 * * * *')
  }

  stages {
    stage('Checkout main') {
      steps {
        deleteDir()
        checkout scm
        sh '''#!/usr/bin/env bash
          set -Eeuo pipefail
          remote=$(git remote get-url origin)
          case "$remote" in
            *github.com*/codex2api.git|*github.com:*/codex2api.git) ;;
            *) echo "unexpected codex2api SCM remote: $remote" >&2; exit 1 ;;
          esac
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
          grep -q "^TARGET_HEAD=$COMMIT$" deployment-report.txt
          grep -q '^DEPLOY_RESULT=SUCCESS$' deployment-report.txt
          curl -fsS http://127.0.0.1:3001/health | tee production-health.json
          curl -fsS http://127.0.0.1:8001/health | tee bridge-health.json
          curl -fsS http://216.227.169.94:3002/health | tee direct-health.json
          curl --resolve codex2api.dstopology.com:443:127.0.0.1 \
            -fsS https://codex2api.dstopology.com/health | tee public-health.json
          for f in production-health.json bridge-health.json direct-health.json public-health.json; do
            grep -q '"status":"ok"' "$f"
          done
        '''
      }
    }
  }

  post {
    always {
      archiveArtifacts artifacts: 'deployment-report.txt,production-health.json,bridge-health.json,direct-health.json,public-health.json',
        allowEmptyArchive: true,
        fingerprint: true
    }
  }
}
