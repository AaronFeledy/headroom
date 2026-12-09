#pragma once

#include <QProcessEnvironment>

namespace ProcessEnv {
// Remove Headroom server/auth/launcher secrets before starting child helpers
// or SSH commands that do not own server configuration or restart handoff.
inline QProcessEnvironment scrubbed(QProcessEnvironment environment = QProcessEnvironment::systemEnvironment())
{
    for (const auto *key : {
             "USAGE_AUTH_TOKEN",
             "USAGE_CONFIG",
             "HEADROOM_AUTH_TOKEN",
             "HEADROOM_AUTH_TOKEN_FILE",
             "HEADROOM_CREDENTIAL_SNAPSHOT_ROOT",
             "HEADROOM_PUBLIC_LAUNCHER_PID",
             "HEADROOM_PUBLIC_LAUNCHER_PATH",
             "HEADROOM_PUBLIC_LAUNCHER_TOKEN",
         })
        environment.remove(QString::fromLatin1(key));
    return environment;
}
}
