plugins {
    id("com.android.library")
}

android {
    namespace = "com.example.unused"
    compileSdk = 36
    defaultConfig {
        minSdk = 24
    }
}

dependencies {
    implementation(project(":inner"))
    implementation(project(":lib"))
}
