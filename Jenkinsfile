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
        sh '''
          set -eu
          git fetch origin main
          test "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)"
          printf 'SOURCE_COMMIT=%s\n' "$(git rev-parse HEAD)"
        '''
      }
    }

    stage('Build frontend') {
      steps {
        dir('frontend') {
          sh '''
            set -eu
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
        sh '''
          set -eu
          sudo -n /usr/local/sbin/deploy-codex2api-main "$GIT_COMMIT" \
            | tee deployment-report.txt
        '''
      }
    }

    stage('Verify production') {
      steps {
        sh '''
          set -eu
          test "$(git -C /opt/codex2api rev-parse HEAD)" = "$GIT_COMMIT"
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
