plugins {
    id("com.android.application") version "8.11.1"
}

android {
    namespace = "org.remote.probe"
    compileSdk = 36

    defaultConfig {
        // Keep the installed application ID so upgrades retain app data and Keystore entries.
        applicationId = "org.romate.probe"
        minSdk = 30
        targetSdk = 36
        versionCode = 1
        versionName = "0.1-probe"
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}
