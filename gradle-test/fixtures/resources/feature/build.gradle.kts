plugins {
    id("com.android.dynamic-feature")
}

android {
    namespace = "com.example.feature"
    compileSdk = 36
    defaultConfig {
        minSdk = 24
    }
}

dependencies {
    implementation(project(":app"))
}
