plugins {
    id("com.android.test")
}

android {
    namespace = "com.example.e2e"
    compileSdk = 36
    targetProjectPath = ":app"
    defaultConfig {
        minSdk = 24
    }
}
